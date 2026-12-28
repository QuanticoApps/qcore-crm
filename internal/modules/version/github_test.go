package version

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	runsHere = "1111111111111111111111111111111111111111"
	onMain   = "2222222222222222222222222222222222222222"
)

// github stands in for the three addresses. A nil answer works; asked counts.
type github struct {
	branch, file, list func(http.ResponseWriter)
	number             int
	entries            int // in the list; 0 is the two that matter
	asked              map[string]int
}

func (g *github) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	path, _, _ := strings.Cut(q.URL.Path[1:], "/")
	g.asked[path]++
	if answer := map[string]func(http.ResponseWriter){"branch": g.branch, "file": g.file, "list": g.list}[path]; answer != nil {
		answer(w)
		return
	}
	switch path {
	case "branch":
		fmt.Fprintf(w, "001e# service=git-upload-pack\n00000155%s HEAD\x00caps symref=HEAD:refs/heads/main\n003f%s refs/heads/other\n003d%s refs/heads/main\n0000", onMain, runsHere, onMain)
	case "file":
		fmt.Fprintf(w, "%d Do a new thing\n1 Older\n", g.number)
	case "list":
		out := []string{fmt.Sprintf(`{"sha":%q,"commit":{"message":"Newest","tree":{"sha":"tree2"}}}`, onMain),
			fmt.Sprintf(`{"sha":%q,"commit":{"message":"Older","tree":{"sha":"tree1"}}}`, runsHere)}
		for i := len(out); i < g.entries; i++ {
			out = append(out, fmt.Sprintf(`{"sha":"%040d","commit":{"message":"Old"}}`, i))
		}
		fmt.Fprint(w, "["+strings.Join(out, ",")+"]")
	}
}

func answers(status int, headers ...string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
	}
}

func usedUp(until time.Time) func(http.ResponseWriter) {
	return answers(403, "X-RateLimit-Limit", "60", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", strconv.FormatInt(until.Unix(), 10))
}

func onGitHub(t *testing.T, g *github, tree string, more map[string]string) *railway {
	t.Helper()
	g.asked = map[string]int{}
	server := httptest.NewServer(g)
	t.Cleanup(server.Close)
	r := newRailway(Info{}, t.TempDir(), func(name string) string {
		if value := more[name]; value != "" {
			return value
		}
		return map[string]string{"RAILWAY_PROJECT_ID": "p1", "QCORE_VERSIONS_URL": server.URL + "/list",
			"QCORE_VERSION_FILE_URL": server.URL + "/file/{sha}", "QCORE_VERSION_BRANCH_URL": server.URL + "/branch"}[name]
	})
	r.tree = tree
	return r
}

func official(sha string) map[string]string {
	return map[string]string{"RAILWAY_GIT_COMMIT_SHA": sha, "RAILWAY_GIT_REPO_OWNER": "QuanticoApps", "RAILWAY_GIT_REPO_NAME": "qcore-crm"}
}

var then = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestLookWithoutTheList(t *testing.T) {
	next, older := number+1, number-1
	refuses := usedUp(then.Add(time.Hour))
	copied := map[string]string{"RAILWAY_GIT_COMMIT_SHA": "9999", "RAILWAY_GIT_REPO_OWNER": "someone", "RAILWAY_GIT_REPO_NAME": "their-crm"}
	said := fmt.Sprintf("Version %d: Do a new thing", next)
	tests := []struct {
		name          string
		github        github
		tree          string
		env           map[string]string
		newer, latest string
		sure          bool
		whose         whose
		lists         int // times the limited list was asked
	}{
		{"one of ours, by Railway", github{number: next}, "", official(runsHere), said, "", false, ours, 0},
		{"one of ours, the newest", github{number: number}, "", official(onMain), "", "", true, ours, 0},
		{"one of ours, only guides changed since", github{number: number}, "", official(runsHere), "", "", true, ours, 0},
		{"one of ours, ahead of the main line", github{number: older}, "", official(runsHere), "", "", true, ours, 0},
		{"not known, the list refuses", github{number: next, list: refuses}, "tree1", nil, said, "", false, unknown, 1},
		{"not known, the list knows its files", github{number: next}, "tree1", nil, said, "", false, ours, 1},
		{"not known, not in the whole list", github{number: next}, "tree9", nil, "", said, false, changed, 1},
		{"not known, older than the list may be", github{number: next, entries: 100}, "tree9", nil, said, "", false, unknown, 1},
		{"a changed copy of another repository", github{number: next, entries: 100}, "tree9", copied, "", said, false, changed, 1},
		{"git's address fails", github{number: next, branch: answers(502)}, "", official(runsHere), said, "", false, ours, 1},
		{"the file fails", github{number: next, file: answers(429)}, "", official(runsHere), "Newest", "", false, ours, 1},
	}
	for _, test := range tests {
		r := onGitHub(t, &test.github, test.tree, test.env)
		if err := r.look(then); err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		title := func(info *Info) string {
			if info == nil {
				return ""
			}
			return info.Title
		}
		got := r.current()
		if title(got.Newer) != test.newer || title(got.Latest) != test.latest || got.Sure != test.sure || r.whose != test.whose || test.github.asked["list"] != test.lists {
			t.Errorf("%s: newer %q, latest %q, sure %v, whose %d, the list asked %d times", test.name, title(got.Newer), title(got.Latest), got.Sure, r.whose, test.github.asked["list"])
		}
		if r.newest.sha != onMain {
			t.Errorf("%s: an update would ask for %q", test.name, r.newest.sha)
		}
	}
}

func TestWhyALookFailed(t *testing.T) {
	soon, late := then.Add(5*time.Minute), then.Add(40*time.Minute)
	tests := []struct {
		name         string
		branch, list func(http.ResponseWriter)
		why          string
		wait, next   time.Time
	}{
		{"both refuse", answers(429, "Retry-After", "300"), usedUp(late), "", soon, then.Add(lookAgain)},
		{"both refuse for long", usedUp(late.Add(time.Minute)), usedUp(late), "", late, late},
		{"no time is named", answers(429), answers(403), "", then.Add(leastWait), then.Add(lookAgain)},
		{"an error, and a refusal", answers(502), usedUp(late), "GitHub answered with an error: 502 Bad Gateway.", time.Time{}, then.Add(lookAgain)},
		{"an answer that is not one", answers(200), answers(200), "GitHub's answer could not be read.", time.Time{}, then.Add(lookAgain)},
	}
	for _, test := range tests {
		r := onGitHub(t, &github{branch: test.branch, list: test.list}, "tree1", nil)
		if err := r.look(then); err == nil {
			t.Errorf("%s: no error", test.name)
			continue
		}
		got := r.current()
		if got.LookWhy != test.why || (got.LookWait == nil) != test.wait.IsZero() || got.LookWait != nil && !got.LookWait.Equal(test.wait) ||
			got.NextLook == nil || !got.NextLook.Equal(test.next) || !r.next.Equal(test.next) {
			t.Errorf("%s: %q, wait %v, next %v", test.name, got.LookWhy, got.LookWait, got.NextLook)
		}
	}
	if why := whyNoAnswer(errors.New("refused")); why != "The CRM could not reach GitHub." {
		t.Error(why)
	}
}

// While GitHub has asked the CRM to wait, a press asks nothing. After that it looks.
func TestCheckNowWaits(t *testing.T) {
	g := &github{branch: usedUp(then.Add(40 * time.Minute)), list: usedUp(then.Add(40 * time.Minute)), number: number + 1}
	r := onGitHub(t, g, "tree1", nil)
	for _, after := range []time.Duration{0, time.Minute, 39 * time.Minute} {
		r.checkNow(then.Add(after))
	}
	if g.asked["branch"] != 1 || g.asked["list"] != 1 {
		t.Fatalf("asked GitHub %v", g.asked)
	}
	g.branch, g.list = nil, nil
	r.checkNow(then.Add(40 * time.Minute))
	if got := r.current(); got.Newer == nil || got.LookFailed != nil || got.LookWait != nil || got.NextLook != nil {
		t.Fatalf("after the wait: %+v", got)
	}
}

// What the CRM found without the list can be brought in, and the newer server
// knows itself, also after Railway deploys it again under another id.
func TestUpdateWithoutTheList(t *testing.T) {
	g := &github{number: number, list: usedUp(then.Add(time.Hour))}
	r := onGitHub(t, g, "tree2", map[string]string{"RAILWAY_DEPLOYMENT_ID": "d2"})
	r.settle = 0
	r.last = deployed{SHA: onMain, ID: "d2", Number: number, Title: "Version 9: x", Going: true}
	r.resume()
	if got := r.current(); !got.Result.ok() || r.last.Tree != "tree2" {
		t.Fatalf("%+v, by files %q", got.Result, r.last.Tree)
	}
	r.deployment = "d3"
	if err := r.look(then); err != nil {
		t.Fatal(err)
	}
	if got := r.current(); !got.Sure || got.ID != short(onMain) || r.whose != ours || g.asked["list"] != 0 {
		t.Fatalf("deployed again: %+v, asked %v", got, g.asked)
	}
	// Only the number tells it: a success, but not proof of whose program it is.
	r = onGitHub(t, g, "tree2", map[string]string{"RAILWAY_DEPLOYMENT_ID": "d5"})
	r.settle, r.last = 0, deployed{SHA: onMain, ID: "d4", Number: number, Going: true}
	r.resume()
	if !r.current().Result.ok() || r.last.Tree != "" {
		t.Fatalf("by its number: %+v", r.last)
	}
}

// A copy that may have changes of its own is not replaced without a press.
func TestNotByItselfWhenUnknown(t *testing.T) {
	for _, known := range []bool{false, true} {
		fake := &standIn{kind: "Authorization"}
		server := httptest.NewServer(fake)
		env := map[string]string{"RAILWAY_SERVICE_ID": "s1", "RAILWAY_ENVIRONMENT_ID": "e1", "QCORE_RAILWAY_API": server.URL, "QCORE_RAILWAY_TOKEN": testToken}
		if known {
			for name, value := range official(runsHere) {
				env[name] = value
			}
		}
		now := time.Now()
		r := onGitHub(t, &github{number: number + 1, list: usedUp(now.Add(time.Hour))}, "tree1", env)
		r.followEvery = time.Hour
		if err := setAuto(r.dataDir, true); err != nil {
			t.Fatal(err)
		}
		r.checkNow(now)
		r.updateByItself(now)
		if (len(fake.deployed) == 1) != known {
			t.Errorf("known %v: asked by itself for %v", known, fake.deployed)
		}
		if !known {
			if err := r.update(now); err != nil || len(fake.deployed) != 1 || r.last.Number != number+1 {
				t.Errorf("a press: %v, asked for %v", err, fake.deployed)
			}
		}
		server.Close()
	}
}
