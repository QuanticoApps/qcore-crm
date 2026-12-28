package version

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Railway builds and restarts the server itself, so there is no start.sh to say
// which version runs and no update.sh to look for a newer one. The server there
// asks GitHub: see github.go.

const (
	lookEvery = 6 * time.Hour
	lookAgain = 15 * time.Minute // after a look that failed, or later when GitHub says so
	lookGap   = 10 * time.Second // a look asked for sooner than this after the last is not repeated
	lookTick  = 30 * time.Second // how often it is seen whether a look is due
)

// whose says what this server was built from. Only our own versions may be
// replaced by a newer one without a press.
type whose int

const (
	unknown whose = iota
	ours          // a version of the public repository
	changed       // a copy with changes of its own, or older than GitHub's list
)

// tree is git's id for the files the server was built from. The Dockerfile
// passes it in. GitHub lists the same id with each version.
var tree string

// railway is what the server on Railway knows about versions.
type railway struct {
	// Where it asks GitHub, and what it read last; guarded by looking.
	branch, file, list source
	top                top
	whose              whose // guarded by looking and mu: held both to change it, either to read it
	elsewhere          bool  // Railway built it from another repository than ours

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
	next     time.Time // when it looks by itself again
	newest   newest    // at the last look that worked
	last     deployed  // the last update asked for
	key      savedKey  // the token pasted under Setup, if any
	deployer *deployer // nil without a Railway token
}

// newest is what an update asks Railway for. The tree and the number are how the
// newer server knows itself; one of them may be missing.
type newest struct {
	sha, tree string
	number    int
}

// newRailway returns nil when the server does not run on Railway.
func newRailway(info Info, dataDir string, env func(string) string) *railway {
	if env("RAILWAY_PROJECT_ID") == "" {
		return nil
	}
	r := &railway{branch: source{name: "GitHub's git address", url: publicBranch}, file: source{name: "GitHub's file address", url: publicFile},
		list: source{name: "GitHub's list of changes", url: publicVersions}, tree: tree, sha: env("RAILWAY_GIT_COMMIT_SHA"),
		deployment: env("RAILWAY_DEPLOYMENT_ID"), dataDir: dataDir, place: placeOf(env), placeName: env("RAILWAY_ENVIRONMENT_NAME"), followEvery: followEvery, settle: settle}
	if url := env("QCORE_VERSIONS_URL"); url != "" { // a stand-in, for the checks
		r.list.url, r.file.url, r.branch.url = url, env("QCORE_VERSION_FILE_URL"), env("QCORE_VERSION_BRANCH_URL")
	}
	// Railway names the repository only when GitHub started the deploy.
	if repo := env("RAILWAY_GIT_REPO_OWNER") + "/" + env("RAILWAY_GIT_REPO_NAME"); strings.EqualFold(repo, publicRepo) && r.sha != "" {
		r.whose = ours
	} else {
		r.elsewhere = repo != "/"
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
		now := time.Now()
		r.mu.Lock()
		due := !now.Before(r.next)
		r.mu.Unlock()
		if due {
			if err := r.look(now); err != nil {
				log.Printf("could not look for a newer version: %v", err)
			}
			r.updateByItself(time.Now())
		}
		time.Sleep(lookTick)
	}
}

// checkNow looks at once, for the owner who pressed Check now. A look that
// failed is told in what current returns. While GitHub has asked the CRM to
// wait, a press asks nothing.
func (r *railway) checkNow(now time.Time) {
	seen := r.current()
	if seen.LookWait != nil && now.Before(*seen.LookWait) {
		return
	}
	for _, last := range []*time.Time{seen.Looked, seen.LookFailed} {
		if last != nil && now.Sub(*last) < lookGap {
			return
		}
	}
	if err := r.look(now); err != nil {
		log.Printf("could not look for a newer version: %v", err)
	}
}

// look finds the newest version. It asks git's address which change is newest
// and reads the version's number there. GitHub's list of changes is asked only
// when that fails, or while it is not known whose program this is. A failed look
// keeps what the last one found.
func (r *railway) look(now time.Time) error {
	r.looking.Lock()
	defer r.looking.Unlock()
	r.mu.Lock()
	runs, own := r.runs(), r.whose
	r.mu.Unlock()
	if own == unknown && runs != "" && runs != r.sha {
		own = ours // its own Update button brought it, and that asks for our versions only
	}

	var found top // stays empty when the newest is what runs here, or its number cannot be read
	sha, err := r.head(now)
	if err == nil && sha == runs {
		own = ours
	} else if err == nil {
		found, err = r.topOf(sha, now)
	}
	var list []listed
	if err != nil || own == unknown {
		var listErr error
		list, listErr = r.changes(now)
		if listErr != nil && err != nil {
			return r.lookFailed(now, err, listErr)
		}
		if listErr != nil {
			log.Printf("found the newest version, but not yet whether this is one of ours: %v", listErr)
		}
	}
	at := -1 // where this server is in the list
	for i, version := range list {
		if version.SHA == r.sha || r.tree != "" && version.Commit.Tree.SHA == r.tree {
			at = i
			break
		}
	}
	switch {
	case at >= 0:
		own = ours
	case own == unknown && list != nil && (r.elsewhere || strconv.Itoa(len(list)) != listLength):
		own = changed // not in the list, which holds every change there is or belongs to another repository
	}
	if err != nil && sha == "" {
		sha = list[0].SHA
		if at != 0 {
			if found, err = r.topOf(sha, now); err != nil && !errors.Is(err, errNotAsked) {
				log.Printf("could not read the number of the newer version: %v", err)
			}
		}
	}

	latest, target := Info{ID: short(sha), Title: plainTitle(list)}, newest{sha: sha, number: found.number}
	if list != nil && list[0].SHA == sha {
		latest.Date, target.tree = list[0].Commit.Committer.Date, list[0].Commit.Tree.SHA
	}
	// A change that raised no number changed nothing in the program.
	newer := at != 0 && sha != runs
	if found.number > 0 {
		latest.Title, newer = found.name(), found.number > number
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.whose, r.newest, r.next = own, target, now.Add(lookEvery)
	r.seen.Looked, r.seen.LookFailed, r.seen.LookWhy, r.seen.LookWait, r.seen.NextLook = &now, nil, "", nil, nil
	r.seen.Newer, r.seen.Latest, r.seen.Sure = nil, nil, false
	if at >= 0 {
		r.seen.Info = list[at].info()
		// A merge is what runs here, so what it changed is in this program's list.
		if len(list[at].Parents) > 1 {
			r.seen.Info.Title = title
		}
	} else if r.seen.ID == "" && runs != "" {
		r.seen.Info = Info{ID: short(runs), Title: title}
	}
	switch {
	case own == changed:
		r.seen.Latest = &latest
	case newer:
		r.seen.Newer = &latest
	default:
		r.seen.Sure = true
	}
	return nil
}

// runs is the change this server was built from, or empty. Railway names it only
// when GitHub started the deploy; after a press on Update it is what was asked for.
func (r *railway) runs() string {
	if r.sha == "" && r.last.SHA != "" && r.brought(r.last) {
		return r.last.SHA
	}
	return r.sha
}

// lookFailed notes why neither way worked, and when to try again: after a
// while, or when GitHub said, whichever is later. Of the two ways the one that
// may be tried first counts, and is the one told.
func (r *railway) lookFailed(now time.Time, direct, list error) error {
	var first *problem
	var next time.Time
	for _, err := range []error{direct, list} {
		var one *problem
		if !errors.As(err, &one) {
			continue
		}
		again := now.Add(lookAgain)
		if one.wait.After(again) {
			again = one.wait
		}
		if first == nil || again.Before(next) {
			first, next = one, again
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next = next
	r.seen.LookFailed, r.seen.Sure, r.seen.NextLook = &now, false, &next
	r.seen.LookWhy, r.seen.LookWait = first.why, nil
	if !first.wait.IsZero() {
		r.seen.LookWait = &first.wait
	}
	return fmt.Errorf("%w; %w", direct, list) // on one line of the log
}
