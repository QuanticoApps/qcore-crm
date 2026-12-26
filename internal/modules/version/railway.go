package version

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Railway builds and restarts the server itself, so there is no start.sh to say
// which version runs and no update.sh to look for a newer one. The server there
// reads the public list of versions on GitHub, and finds itself in it.

const (
	publicVersions = "https://api.github.com/repos/QuanticoApps/qcore-crm/commits?sha=main&per_page=100"
	lookEvery      = 6 * time.Hour
	lookAgain      = 15 * time.Minute // after a look that failed
)

// tree is git's id for the files the server was built from. The Dockerfile
// passes it in. GitHub lists the same id with each version.
var tree string

// railway is what the server on Railway knows about versions.
type railway struct {
	url  string // the list of versions
	tree string // content id of the files it was built from; may be empty
	sha  string // the change Railway says it built; may be empty

	mu   sync.Mutex
	seen view
}

// newRailway returns nil when the server does not run on Railway.
func newRailway(info Info, env func(string) string) *railway {
	if env("RAILWAY_PROJECT_ID") == "" {
		return nil
	}
	r := &railway{url: publicVersions, tree: tree, sha: env("RAILWAY_GIT_COMMIT_SHA")}
	// Railway names the change only when GitHub started the deploy.
	if info.ID == "" && r.sha != "" {
		info = Info{ID: short(r.sha), Title: firstLine(env("RAILWAY_GIT_COMMIT_MESSAGE"))}
	}
	r.seen = view{Info: info, Railway: true}
	return r
}

func (r *railway) current() view {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen
}

func (r *railway) keepLooking() {
	for {
		wait := lookEvery
		if err := r.look(time.Now()); err != nil {
			log.Printf("could not look for a newer version: %v", err)
			wait = lookAgain
		}
		time.Sleep(wait)
	}
}

// look reads the list of versions, newest first. A failed look keeps what the
// last one found.
func (r *railway) look(now time.Time) error {
	list, err := readVersions(r.url)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.seen.LookFailed, r.seen.Sure = &now, false
		return err
	}
	r.seen.Looked, r.seen.LookFailed = &now, nil
	r.seen.Newer, r.seen.Latest, r.seen.Sure = nil, nil, false
	newest := list[0].info()
	for i, version := range list {
		if version.SHA != r.sha && (r.tree == "" || version.Commit.Tree.SHA != r.tree) {
			continue
		}
		r.seen.Info = version.info()
		if i == 0 {
			r.seen.Sure = true
		} else {
			r.seen.Newer = &newest
		}
		return nil
	}
	// Older than the whole list, or a copy with changes of its own.
	r.seen.Latest = &newest
	return nil
}

// listed is one version as GitHub lists it.
type listed struct {
	SHA    string `json:"sha"`
	Commit struct {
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

func readVersions(url string) ([]listed, error) {
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "qcore-crm") // GitHub refuses a request without one
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s", response.Status)
	}
	var list []listed
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("GitHub listed no versions")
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
