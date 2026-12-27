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
	lookGap        = 10 * time.Second // a look asked for sooner than this after the last is not repeated
)

// tree is git's id for the files the server was built from. The Dockerfile
// passes it in. GitHub lists the same id with each version.
var tree string

// railway is what the server on Railway knows about versions.
type railway struct {
	url string // the list of versions

	// fileURL is where a version's own versions.txt is read; empty reads none.
	fileURL         string
	namedSHA, named string // the last name read, and whose it is; guarded by looking

	tree string // content id of the files it was built from; may be empty
	sha  string // the change Railway says it built; may be empty

	deployment string   // this deploy's id at Railway
	dataDir    string   // where the last update asked for is noted
	place      deployer // where on Railway it runs
	placeName  string   // the environment there, by name; may be empty
	variable   bool     // the token comes from the variable, which wins over a saved one
	shared     bool     // anyone may make an account here, so none of them holds the server's key
	// The waits of the same names, which the tests shorten.
	followEvery, settle time.Duration

	looking  sync.Mutex // one look at a time
	updating sync.Mutex // one press at a time
	keying   sync.Mutex // one change of the key at a time
	mu       sync.Mutex // guards what follows
	seen     view
	newest   listed    // the newest version at the last look that worked
	last     deployed  // the last update asked for
	key      savedKey  // the token pasted under Setup, if any
	deployer *deployer // nil without a Railway token
}

// newRailway returns nil when the server does not run on Railway.
func newRailway(info Info, dataDir string, env func(string) string) *railway {
	if env("RAILWAY_PROJECT_ID") == "" {
		return nil
	}
	r := &railway{url: publicVersions, fileURL: publicFile, tree: tree, sha: env("RAILWAY_GIT_COMMIT_SHA"),
		deployment: env("RAILWAY_DEPLOYMENT_ID"), dataDir: dataDir, place: placeOf(env), placeName: env("RAILWAY_ENVIRONMENT_NAME"), followEvery: followEvery, settle: settle}
	if url := env("QCORE_VERSIONS_URL"); url != "" { // a stand-in, for the checks
		r.url, r.fileURL = url, env("QCORE_VERSION_FILE_URL")
	}
	// Railway names the change only when GitHub started the deploy.
	if info.ID == "" && r.sha != "" {
		info = Info{ID: short(r.sha), Title: firstLine(env("RAILWAY_GIT_COMMIT_MESSAGE"))}
		if strings.HasPrefix(info.Title, "Merge ") {
			info.Title = title
		}
	}
	r.seen = view{Info: info, Number: number, Railway: true}
	r.recall()
	r.deployer = r.place.with(env(tokenName))
	r.variable = r.deployer != nil
	r.useKey(readKey(dataDir))
	return r
}

func (r *railway) current() view {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.seen
	out.CanUpdate, out.Result, out.Auto = r.deployer != nil, r.last.Result, autoOn(r.dataDir)
	out.Key = r.keyView()
	if r.last.Going {
		out.Asked, out.Result = AskUpdate, nil
	}
	return out
}

func (r *railway) keepLooking() {
	for {
		wait := lookEvery
		if err := r.look(time.Now()); err != nil {
			log.Printf("could not look for a newer version: %v", err)
			wait = lookAgain
		}
		r.updateByItself(time.Now())
		time.Sleep(wait)
	}
}

// checkNow looks at once, for the owner who pressed Check now. A look that
// failed is told in what current returns.
func (r *railway) checkNow(now time.Time) {
	seen := r.current()
	for _, last := range []*time.Time{seen.Looked, seen.LookFailed} {
		if last != nil && now.Sub(*last) < lookGap {
			return
		}
	}
	if err := r.look(now); err != nil {
		log.Printf("could not look for a newer version: %v", err)
	}
}

// look reads the list of versions, newest first. A failed look keeps what the
// last one found.
func (r *railway) look(now time.Time) error {
	r.looking.Lock()
	defer r.looking.Unlock()
	list, err := readVersions(r.url)
	at, name := -1, "" // where this server is in the list, and what the newest is called
	if err == nil {
		for i, version := range list {
			if version.SHA == r.sha || r.tree != "" && version.Commit.Tree.SHA == r.tree {
				at = i
				break
			}
		}
		if at != 0 {
			name = r.nameNewest(list)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.seen.LookFailed, r.seen.Sure = &now, false
		return err
	}
	r.seen.Looked, r.seen.LookFailed = &now, nil
	r.seen.Newer, r.seen.Latest, r.seen.Sure = nil, nil, false
	r.newest = list[0]
	newest := list[0].info()
	newest.Title = name
	if at < 0 {
		// Older than the whole list, or a copy with changes of its own.
		r.seen.Latest = &newest
		return nil
	}
	r.seen.Info = list[at].info()
	// A merge is what runs here, so what it changed is in this program's list.
	if len(list[at].Parents) > 1 {
		r.seen.Info.Title = title
	}
	if at == 0 {
		r.seen.Sure = true
	} else {
		r.seen.Newer = &newest
	}
	return nil
}

// listed is one version as GitHub lists it.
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
