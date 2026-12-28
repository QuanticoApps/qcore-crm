package version

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// What the CRM on Railway asks GitHub, without signing in. GitHub answers its
// list of changes only 60 times an hour for one internet address, and what runs
// on Railway may share its address with others. So that list is asked last. The
// other two addresses do not count against that limit: the one git itself asks
// for the newest change, and the one that gives a file as it is in a change.
// An answer saved with its ETag would not help: GitHub leaves that out of the
// count only for those who sign in.

const (
	publicRepo     = "QuanticoApps/qcore-crm"
	publicBranch   = "https://github.com/" + publicRepo + ".git/info/refs?service=git-upload-pack"
	publicFile     = "https://raw.githubusercontent.com/" + publicRepo + "/{sha}/internal/modules/version/versions.txt"
	publicVersions = "https://api.github.com/repos/" + publicRepo + "/commits?sha=main&per_page=" + listLength

	listLength = "100"            // the most GitHub gives at once
	leastWait  = time.Minute      // what GitHub asks for when it names no time
	mostWait   = 2 * time.Hour    // a longer one is a mistake, here or there
	patience   = 10 * time.Second // for one answer
)

// source is one address at GitHub, and until when GitHub asked to leave it alone.
type source struct {
	name, url string // an empty url is not asked
	until     time.Time
}

// problem is why an address gave no answer. wait is until when GitHub asked the
// CRM to wait, if it did; why says the rest to the owner.
type problem struct {
	why  string
	wait time.Time
	err  error
}

func (p *problem) Error() string {
	if p.wait.IsZero() {
		return p.err.Error()
	}
	return fmt.Sprintf("%v; not asking again before %s", p.err, p.wait.UTC().Format(time.RFC3339))
}

var errNotAsked = errors.New("there is no address to ask")

// read gets up to limit bytes of an answer.
func (s *source) read(url string, limit int64, now time.Time) ([]byte, error) {
	fail := func(why string, err error) error {
		return &problem{why: why, err: fmt.Errorf("%s: %w", s.name, err)}
	}
	if s.url == "" {
		return nil, errNotAsked
	}
	if now.Before(s.until) {
		return nil, &problem{wait: s.until, err: fmt.Errorf("%s: GitHub asked to wait", s.name)}
	}
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fail("The address to ask is wrong.", err)
	}
	request.Header.Set("User-Agent", "qcore-crm") // GitHub refuses a request without one
	client := http.Client{Timeout: patience}
	response, err := client.Do(request)
	if err != nil {
		return nil, fail(whyNoAnswer(err), err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusTooManyRequests:
		s.until = waitUntil(response.Header, now)
		return nil, &problem{wait: s.until, err: fmt.Errorf("%s: GitHub answered %s, limit %s, left %s", s.name, response.Status,
			orNone(response.Header.Get("X-RateLimit-Limit")), orNone(response.Header.Get("X-RateLimit-Remaining")))}
	default:
		return nil, fail("GitHub answered with an error: "+response.Status+".", fmt.Errorf("GitHub answered %s", response.Status))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit))
	if err != nil {
		return nil, fail(whyNoAnswer(err), err)
	}
	return body, nil
}

func (s *source) unreadable(err error) error {
	return &problem{why: "GitHub's answer could not be read.", err: fmt.Errorf("%s: %w", s.name, err)}
}

func whyNoAnswer(err error) string {
	var slow net.Error
	if errors.As(err, &slow) && slow.Timeout() {
		return "GitHub did not answer in time."
	}
	return "The CRM could not reach GitHub."
}

func orNone(text string) string {
	if text == "" {
		return "not told"
	}
	return text
}

// waitUntil is when GitHub may be asked again after it refused, by the rules at
// docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api.
func waitUntil(header http.Header, now time.Time) time.Time {
	until := now
	if seconds, err := strconv.ParseInt(header.Get("Retry-After"), 10, 32); err == nil {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && header.Get("X-RateLimit-Remaining") == "0" {
		until = time.Unix(reset, 0)
	}
	if least := now.Add(leastWait); until.Before(least) {
		return least
	}
	if most := now.Add(mostWait); until.After(most) {
		return most
	}
	return until
}

// head is the id of the newest change on the main line, as git is told it.
func (r *railway) head(now time.Time) (string, error) {
	body, err := r.branch.read(r.branch.url, 4<<20, now)
	if err != nil {
		return "", err
	}
	// Each line is a length, a change's id and a branch's name.
	for _, line := range strings.Split(string(body), "\n") {
		if line, ok := strings.CutSuffix(line, " refs/heads/main"); ok && len(line) == 4+40 && strings.Trim(line, "0123456789abcdef") == "" {
			return line[4:], nil
		}
	}
	return "", r.branch.unreadable(errors.New("no main line in the answer"))
}

// top is the first line of the list of versions as a change has it: the number
// of that version and what it brought. What was read last is kept.
type top struct {
	sha    string
	number int
	title  string
}

func (t top) name() string { return fmt.Sprintf("Version %d: %s", t.number, t.title) }

func (r *railway) topOf(sha string, now time.Time) (top, error) {
	if r.top.sha == sha {
		return r.top, nil
	}
	body, err := r.file.read(strings.ReplaceAll(r.file.url, "{sha}", sha), 4096, now)
	if err != nil {
		return top{}, err
	}
	list := string(body)
	read := top{sha: sha, number: newestOf(list), title: titleOf(list)}
	if read.number < 1 || read.title == "" {
		return top{}, r.file.unreadable(errors.New("no version on the first line"))
	}
	r.top = read
	return read, nil
}

// listed is one change as GitHub lists it.
type listed struct {
	SHA     string     `json:"sha"`
	Parents []struct{} `json:"parents"` // two or more for a merge
	Commit  struct {
		Message   string `json:"message"`
		Committer struct {
			Date string `json:"date"`
		} `json:"committer"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	} `json:"commit"`
}

func (l listed) info() Info {
	return Info{ID: short(l.SHA), Date: l.Commit.Committer.Date, Title: firstLine(l.Commit.Message)}
}

// changes is GitHub's list of the latest changes, newest first.
func (r *railway) changes(now time.Time) ([]listed, error) {
	body, err := r.list.read(r.list.url, 8<<20, now)
	if err != nil {
		return nil, err
	}
	var list []listed
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, r.list.unreadable(err)
	}
	if len(list) == 0 {
		return nil, r.list.unreadable(errors.New("GitHub listed no versions"))
	}
	return list, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}
