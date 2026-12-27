package version

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// The owner may paste the Railway token under Setup instead of putting it in a
// variable. The screens call it a key. It is checked with Railway first, then
// kept in a file of its own in the data directory, readable by the server only.
// It is not scrambled: what could read it again would have to lie beside it.
// It is never sent back; the last characters tell one key from another.

const (
	// A project key reaches one environment of one project. A wide one reaches a
	// whole workspace, or everything the person has on Railway.
	projectKey = "project"
	wideKey    = "wide"

	maxKey     = 500 // characters
	keyChecks  = 10  // checks allowed in each keyWindow
	keyWindow  = 10 * time.Minute
	railwayWeb = "https://railway.com"
)

type savedKey struct {
	Key  string    `json:"key"`
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
}

// keyView is what the screens may know of the key.
type keyView struct {
	Variable bool       `json:"variable"`        // the one in the variable is in use
	Saved    bool       `json:"saved"`           // one is saved here, in use or not
	Ends     string     `json:"ends,omitempty"`  // the last characters of the saved one
	Kind     string     `json:"kind,omitempty"`  // of the saved one
	At       *time.Time `json:"at,omitempty"`    // when it was saved
	CanSave  bool       `json:"can_save"`        // one can be pasted here
	Place    string     `json:"place,omitempty"` // the environment the CRM runs in, by name
	MakeURL  string     `json:"make_url"`        // where Railway makes a key for this project
	OpenURL  string     `json:"open_url"`        // this CRM's own page on Railway
}

func keyFile(dataDir string) string { return filepath.Join(folder(dataDir), "railway-key.json") }

func readKey(dataDir string) savedKey {
	var saved savedKey
	raw, err := os.ReadFile(keyFile(dataDir))
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Print("could not read the saved Railway key; paste it again under Setup")
		return savedKey{}
	}
	return saved
}

func writeKey(dataDir string, saved savedKey) error {
	if err := os.MkdirAll(folder(dataDir), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	path := keyFile(dataDir)
	if err := os.WriteFile(path+".new", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// with is this place on Railway, asked with the given token; nil when there is
// no token, or Railway did not name the place.
func (d deployer) with(token string) *deployer {
	d.token = strings.TrimSpace(token)
	if d.token == "" || !d.placed() {
		return nil
	}
	return &d
}

func (d deployer) placed() bool { return d.service != "" && d.environment != "" }

// useKey takes a saved key into use, unless the variable holds one. r.mu is held.
func (r *railway) useKey(saved savedKey) {
	r.key = saved
	if !r.variable {
		r.deployer = r.place.with(saved.Key)
	}
}

// asker is what asks Railway now; nil without a token.
func (r *railway) asker() *deployer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deployer
}

// keyView is told with the rest of current. r.mu is held.
func (r *railway) keyView() *keyView {
	d := r.place
	project := railwayWeb + "/project/" + url.PathEscape(d.project)
	environment := "?environmentId=" + url.QueryEscape(d.environment)
	out := &keyView{Variable: r.variable, Saved: r.key.Key != "", Kind: r.key.Kind, Place: r.placeName,
		CanSave: !r.variable && !r.shared && d.placed(),
		MakeURL: project + "/settings/tokens" + environment,
		OpenURL: project + "/service/" + url.PathEscape(d.service) + environment}
	if out.Saved {
		out.Ends, out.At = ends(r.key.Key), &r.key.At
	}
	return out
}

// ends is the last characters of a key long enough that they give nothing away.
func ends(key string) string {
	if len(key) < 10 {
		return ""
	}
	return key[len(key)-4:]
}

var errElsewhere = errors.New("the key is for another place on Railway")

// check asks Railway what the token is, and whether it reaches this CRM. It
// changes nothing there, so it cannot tell whether the token may also deploy.
func (d *deployer) check() (kind string, err error) {
	var own struct {
		ProjectToken struct {
			ProjectID     string `json:"projectId"`
			EnvironmentID string `json:"environmentId"`
		} `json:"projectToken"`
	}
	err = d.ask("Project-Access-Token", d.token, "query { projectToken { projectId environmentId } }", nil, &own)
	if err == nil && own.ProjectToken.ProjectID != "" {
		if own.ProjectToken.ProjectID != d.project || own.ProjectToken.EnvironmentID != d.environment {
			return "", errElsewhere
		}
		return projectKey, nil
	}
	if err != nil && !errors.As(err, new(refused)) {
		return "", err
	}
	var seen struct {
		ServiceInstance struct {
			ID string `json:"id"`
		} `json:"serviceInstance"`
	}
	err = d.ask("Authorization", "Bearer "+d.token, `query instance($service: String!, $environment: String!) {
		serviceInstance(serviceId: $service, environmentId: $environment) { id }
	}`, map[string]any{"service": d.service, "environment": d.environment}, &seen)
	if err == nil && seen.ServiceInstance.ID == "" {
		err = refused{"Railway did not find this CRM with the key"}
	}
	return wideKey, err
}

// saveKey checks a pasted key with Railway and takes it into use. One that
// does not work leaves the earlier one as it was.
func (r *railway) saveKey(key string, now time.Time) error {
	r.keying.Lock()
	defer r.keying.Unlock()
	key = strings.TrimSpace(key)
	if key == "" {
		return platform.BadRequest("Paste the key first.")
	}
	// A header takes plain characters only, and a key has no others.
	if len(key) > maxKey || strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return platform.BadRequest("That is not a Railway key. Copy the key alone, and paste it again.")
	}
	kind, err := r.place.with(key).check()
	switch {
	case errors.Is(err, errElsewhere):
		where := "this CRM's own project and environment"
		if r.placeName != "" {
			where = "this CRM's own project, for the environment " + r.placeName
		}
		return platform.BadRequest("Not saved: this key is for another project or environment on Railway. Make one in %s.", where)
	case errors.As(err, new(refused)):
		return platform.BadRequest("Not saved: Railway does not accept this key. Copy the whole key again, or make a new one.")
	case err != nil:
		log.Printf("could not check the Railway key: %v", err)
		return platform.Errorf(http.StatusBadGateway, "Not saved: Railway did not answer, so the key could not be checked. Try again in a few minutes.")
	}
	saved := savedKey{Key: key, Kind: kind, At: now}
	if err := writeKey(r.dataDir, saved); err != nil {
		return err
	}
	r.mu.Lock()
	r.useKey(saved)
	r.mu.Unlock()
	return nil
}

// removeKey forgets the saved key. Updates by themselves go off with it, so
// that a key added later does not start them again unasked.
func (r *railway) removeKey() error {
	r.keying.Lock()
	defer r.keying.Unlock()
	if err := os.Remove(keyFile(r.dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	r.mu.Lock()
	r.useKey(savedKey{})
	r.mu.Unlock()
	if r.asker() == nil {
		return setAuto(r.dataDir, false)
	}
	return nil
}

// keyRoutes adds the calls that save and remove the key. Only the owner signed
// in with the password may: a program's key may not.
func (r *railway) keyRoutes(app *platform.App) {
	limiter := platform.NewLimiter(keyWindow)
	app.Route("POST", "/v1/update/key", platform.SignedIn, func(q *platform.Request) (any, error) {
		if q.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		if !r.current().Key.CanSave {
			return nil, platform.Conflict("a Railway key cannot be saved here; this CRM takes it from the variable %s", tokenName)
		}
		var in struct {
			Key string `json:"key"`
		}
		if err := q.Decode(&in); err != nil {
			return nil, err
		}
		if ok, wait := limiter.Allow("", keyChecks, time.Now()); !ok {
			return nil, q.TooMany(wait, "too many tries; try again later")
		}
		if err := r.saveKey(in.Key, time.Now()); err != nil {
			return nil, err
		}
		return r.current(), nil
	})
	app.Route("DELETE", "/v1/update/key", platform.SignedIn, func(q *platform.Request) (any, error) {
		if q.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		if r.shared {
			return nil, platform.Conflict("the Railway key cannot be changed here, because anyone may make an account on this server")
		}
		if err := r.removeKey(); err != nil {
			return nil, err
		}
		return r.current(), nil
	})
}
