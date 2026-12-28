package version

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// Updating is done outside the server, by update.sh on the computer that runs
// it. The two talk through a folder in the data directory: the server leaves
// what the owner asked for in "request", and the checker (update.sh, once a
// minute) leaves what it found in "status.json" with the update-report command.
// A request can only say "update" or "look"; it carries nothing to run. When the
// owner lets the CRM update itself, Report leaves the request instead: see auto.go.

const (
	AskUpdate = "update" // bring in the newer version
	AskLook   = "look"   // look on GitHub for one now
	// checkerQuiet is how long the checker may go unheard before it counts as off.
	checkerQuiet = 3 * time.Minute
	// lookFresh is how long a look counts. The checker looks every quarter of an
	// hour, so past this several looks were missed.
	lookFresh = time.Hour
)

// Result is how the last update asked for under Setup ended.
type Result struct {
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// Status is what the checker last reported.
type Status struct {
	Seen   time.Time `json:"seen"`             // when the checker last ran
	Looked time.Time `json:"looked"`           // when it last managed to look on GitHub
	Newer  *Info     `json:"newer,omitempty"`  // the version waiting there, if any
	Latest *Info     `json:"latest,omitempty"` // the newest there, when this copy has changes of its own
	Result *Result   `json:"result,omitempty"` // how the last update ended
	// LookFailed is when it last tried to look and could not; none once a look works.
	LookFailed *time.Time `json:"look_failed,omitempty"`
	Tried      string     `json:"tried,omitempty"` // the version whose update failed last
}

func folder(dataDir string) string { return filepath.Join(dataDir, "_update") }

// Wanted returns what the owner asked for and the checker has not yet done.
func Wanted(dataDir string) string {
	asked, _ := os.ReadFile(filepath.Join(folder(dataDir), "request"))
	if what := strings.TrimSpace(string(asked)); what == AskUpdate || what == AskLook {
		return what
	}
	return ""
}

func ask(dataDir, what string) error {
	if err := os.MkdirAll(folder(dataDir), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder(dataDir), "request"), []byte(what+"\n"), 0o600)
}

func readStatus(dataDir string) (Status, error) {
	var status Status
	saved, err := os.ReadFile(filepath.Join(folder(dataDir), "status.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	return status, json.Unmarshal(saved, &status)
}

// Report records what the checker found. It reads "name=value" lines:
//
//	looked=yes              it looked on GitHub just now
//	look=failed             it tried to look just now and could not
//	newer=known             what follows is all that is waiting, going by the last look
//	newer_id, newer_date, newer_title   the version waiting there; none means this is the newest
//	latest_id, latest_date, latest_title   the newest there, when this copy has changes of its own
//	result=ok or failed, message=...     how an update ended
//	done=yes                what was asked for has been dealt with
//
// Anything not named keeps its last value.
func Report(dataDir string, lines io.Reader, now time.Time) error {
	status, err := readStatus(dataDir)
	if err != nil {
		status = Status{} // an unreadable file is replaced
	}
	said := map[string]string{}
	scanner := bufio.NewScanner(lines)
	for scanner.Scan() {
		if name, value, ok := strings.Cut(scanner.Text(), "="); ok {
			said[strings.TrimSpace(name)] = strings.TrimSpace(value)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	status.Seen = now
	if said["looked"] != "" {
		status.Looked, status.LookFailed = now, nil
	} else if said["look"] == "failed" {
		status.LookFailed = &now
	}
	if said["looked"] != "" || said["newer"] != "" {
		status.Newer, status.Latest = nil, nil
		if said["newer_id"] != "" {
			status.Newer = &Info{ID: said["newer_id"], Date: said["newer_date"], Title: said["newer_title"]}
		}
		if said["latest_id"] != "" {
			status.Latest = &Info{ID: said["latest_id"], Date: said["latest_date"], Title: said["latest_title"]}
		}
	}
	if said["result"] != "" {
		status.Result = &Result{OK: said["result"] == "ok", Message: said["message"], At: now}
		if status.Tried = ""; !status.Result.OK && status.Newer != nil {
			status.Tried = status.Newer.ID
		}
	}
	if err := os.MkdirAll(folder(dataDir), 0o700); err != nil {
		return err
	}
	saved, _ := json.Marshal(status)
	temporary := filepath.Join(folder(dataDir), "status.json.new")
	if err := os.WriteFile(temporary, saved, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(folder(dataDir), "status.json")); err != nil {
		return err
	}
	if said["done"] != "" {
		if err := os.Remove(filepath.Join(folder(dataDir), "request")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return askByItself(dataDir, status)
}

// view is what the Setup screen reads.
type view struct {
	Info
	Number  int        `json:"number"`           // the version number, built in
	Checker bool       `json:"checker"`          // the checker is running on the server
	Asked   string     `json:"asked"`            // what is waiting to be done, if anything
	Looked  *time.Time `json:"looked,omitempty"` // when GitHub was last looked at
	Newer   *Info      `json:"newer,omitempty"`
	Result  *Result    `json:"result,omitempty"`
	// Sure says the last look worked and is recent, so no Newer means this is the newest.
	Sure       bool       `json:"sure"`
	LookFailed *time.Time `json:"look_failed,omitempty"` // when the last look failed, if it did
	// On Railway, why it failed, until when GitHub asked the CRM to wait, and when
	// the CRM looks again by itself.
	LookWhy  string     `json:"look_why,omitempty"`
	LookWait *time.Time `json:"look_wait,omitempty"`
	NextLook *time.Time `json:"next_look,omitempty"`
	Railway  bool       `json:"railway,omitempty"` // it runs on Railway, which does the updating
	// Latest is the newest version on GitHub when this one is not in the list there.
	Latest *Info `json:"latest,omitempty"`
	// CanUpdate says the CRM on Railway holds a token to update itself with.
	CanUpdate bool `json:"can_update,omitempty"`
	Auto      bool `json:"auto"` // the CRM updates itself
	// Key is what the owner may know of that token.
	Key *keyView `json:"railway_key,omitempty"`
}

func current(info Info, dataDir string, now time.Time) view {
	out := view{Info: info, Number: number, Asked: Wanted(dataDir), Auto: autoOn(dataDir)}
	status, err := readStatus(dataDir)
	if err != nil {
		return out
	}
	out.Checker = !status.Seen.IsZero() && now.Sub(status.Seen) < checkerQuiet
	if !status.Looked.IsZero() {
		out.Looked = &status.Looked
	}
	// A newer version already running here is no longer newer.
	if status.Newer != nil && status.Newer.ID != info.ID {
		out.Newer = status.Newer
	}
	out.Result = status.Result
	out.LookFailed = status.LookFailed
	out.Latest = status.Latest
	out.Sure = out.Checker && status.Latest == nil && status.LookFailed == nil && now.Sub(status.Looked) < lookFresh
	return out
}

// request is the owner pressing Update or Check now. Only a person signed in
// with the password may: a key, and so a program or an AI assistant, may not.
func request(info Info, dataDir string, host *railway) platform.Handler {
	return func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		var in struct {
			What string `json:"what"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		if in.What != AskUpdate && in.What != AskLook {
			return nil, platform.BadRequest("ask for update or look")
		}
		if host != nil && in.What == AskLook {
			host.checkNow(time.Now())
			host.updateByItself(time.Now())
			return host.current(), nil
		}
		if host != nil {
			if err := host.update(time.Now()); err != nil {
				return nil, platform.Conflict("%v", err)
			}
			return host.current(), nil
		}
		now := time.Now()
		if !current(info, dataDir, now).Checker {
			return nil, platform.Conflict("the update checker is not running on the server; run ./update.sh there")
		}
		// An update already waiting is not swapped for a look.
		if Wanted(dataDir) != AskUpdate {
			if err := ask(dataDir, in.What); err != nil {
				return nil, err
			}
		}
		return current(info, dataDir, now), nil
	}
}
