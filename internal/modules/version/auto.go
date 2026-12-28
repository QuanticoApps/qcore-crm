package version

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// The owner may let the CRM update itself. It is off until they do, and kept as
// a file in the data directory. A version whose update failed is not tried
// again by itself, so a bad one cannot be tried over and over; a press can.

func autoFile(dataDir string) string { return filepath.Join(folder(dataDir), "auto") }

func autoOn(dataDir string) bool {
	_, err := os.Stat(autoFile(dataDir))
	return err == nil
}

func setAuto(dataDir string, on bool) error {
	if !on {
		if err := os.Remove(autoFile(dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(folder(dataDir), 0o700); err != nil {
		return err
	}
	return os.WriteFile(autoFile(dataDir), []byte("on\n"), 0o600)
}

// askByItself leaves the request a press would, when the checker's last look
// worked and found a version not tried before.
func askByItself(dataDir string, status Status) error {
	if !autoOn(dataDir) || status.LookFailed != nil || status.Newer == nil || status.Newer.ID == status.Tried || Wanted(dataDir) != "" {
		return nil
	}
	return ask(dataDir, AskUpdate)
}

// updateByItself asks Railway for the newest version, when the last look found
// one not tried before. It does not when this may be a copy with changes of its
// own, which the newest version would replace.
func (r *railway) updateByItself(now time.Time) {
	r.mu.Lock()
	due := r.deployer != nil && r.whose == ours && r.seen.Newer != nil && r.seen.LookFailed == nil && !r.last.Going && r.last.SHA != r.newest.sha
	r.mu.Unlock()
	if due && autoOn(r.dataDir) {
		_ = r.update(now) // how it went is told in the Update section
	}
}

// switchAuto is the owner turning updates by itself on or off.
func switchAuto(info Info, dataDir string, host *railway) platform.Handler {
	return func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		var in struct {
			On *bool `json:"on"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		if in.On == nil {
			return nil, platform.BadRequest("say on: true or false")
		}
		now := time.Now()
		if *in.On && host != nil && host.asker() == nil {
			return nil, platform.Conflict("the CRM has no Railway key; see the Update section under Setup")
		}
		if *in.On && host == nil && !current(info, dataDir, now).Checker {
			return nil, platform.Conflict("the update checker is not running on the server; run ./update.sh checker on there")
		}
		if err := setAuto(dataDir, *in.On); err != nil {
			return nil, err
		}
		if host != nil {
			host.updateByItself(now)
			return host.current(), nil
		}
		// A version already waiting is asked for now, so the page says so at once
		// and follows it.
		status, err := readStatus(dataDir)
		if err != nil {
			return nil, err
		}
		if err := askByItself(dataDir, status); err != nil {
			return nil, err
		}
		return current(info, dataDir, now), nil
	}
}
