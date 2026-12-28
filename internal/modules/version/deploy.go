package version

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// On Railway an update is a new deploy, and the server can ask for one when the
// owner has pasted a Railway token under Setup (key.go) or put one in a variable. The server that asks is stopped
// when the newer one starts, so what was asked is kept in the data directory,
// and the newer one says how it ended.
//
// The calls follow docs.railway.com/integrations/api and Railway's own command
// line program, which deploys one version the same way.

const (
	railwayAPI  = "https://backboard.railway.com/graphql/v2"
	tokenName   = "QCORE_RAILWAY_TOKEN"
	followEvery = 10 * time.Second
	// deployLimit is how long a deploy may take before the CRM stops waiting.
	deployLimit = 30 * time.Minute
	// swapLimit is how long this server may still run after Railway says the
	// newer one does.
	swapLimit = 2 * time.Minute
	// settle is how long the newer server must stay up to count as started.
	settle = 20 * time.Second
)

// deployer asks Railway to deploy this service.
type deployer struct {
	url, token, project, service, environment string
}

// placeOf is where on Railway this server runs, with no token to ask with yet.
func placeOf(env func(string) string) deployer {
	d := deployer{url: railwayAPI, project: env("RAILWAY_PROJECT_ID"),
		service: env("RAILWAY_SERVICE_ID"), environment: env("RAILWAY_ENVIRONMENT_ID")}
	if url := env("QCORE_RAILWAY_API"); url != "" { // a stand-in, for the checks
		d.url = url
	}
	return d
}

// refused is Railway answering that it will not do what was asked.
type refused struct{ reason string }

func (r refused) Error() string { return r.reason }

// ask sends one call. Its errors never hold the token.
func (d *deployer) ask(header, value, query string, variables map[string]any, into any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	request, err := http.NewRequest("POST", d.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "qcore-crm")
	request.Header.Set(header, value)
	client := http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return errors.New(d.clean(err.Error()))
	}
	defer response.Body.Close()
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&answer)
	switch {
	case err == nil && len(answer.Errors) > 0:
		return refused{d.clean(answer.Errors[0].Message)}
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return refused{response.Status}
	case response.StatusCode != http.StatusOK:
		return fmt.Errorf("Railway answered %s", response.Status)
	case err != nil:
		return errors.New("Railway's answer could not be read")
	}
	return json.Unmarshal(answer.Data, into)
}

// clean makes a text from outside fit to show: one short line without the token.
func (d *deployer) clean(text string) string {
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, d.token, "(token)")), " ")
	if short := []rune(text); len(short) > 200 {
		text = string(short[:200]) + "…"
	}
	return text
}

// call sends a call with the header Railway wants for the kind of token this
// is: a project token has one of its own.
func (d *deployer) call(query string, variables map[string]any, into any) error {
	var own struct {
		ProjectToken struct {
			ProjectID string `json:"projectId"`
		} `json:"projectToken"`
	}
	err := d.ask("Project-Access-Token", d.token, "query { projectToken { projectId } }", nil, &own)
	if err == nil && own.ProjectToken.ProjectID != "" {
		return d.ask("Project-Access-Token", d.token, query, variables, into)
	}
	if err != nil && !errors.As(err, new(refused)) {
		return err
	}
	return d.ask("Authorization", "Bearer "+d.token, query, variables, into)
}

// deploy starts a deploy of one version and returns its id at Railway.
func (d *deployer) deploy(sha string) (string, error) {
	var out struct {
		ID string `json:"serviceInstanceDeployV2"`
	}
	err := d.call(`mutation deploy($service: String!, $environment: String!, $sha: String!) {
		serviceInstanceDeployV2(serviceId: $service, environmentId: $environment, commitSha: $sha)
	}`, map[string]any{"service": d.service, "environment": d.environment, "sha": sha}, &out)
	if err == nil && out.ID == "" {
		err = errors.New("Railway named no deploy")
	}
	return out.ID, err
}

// status is where a deploy stands, in Railway's word for it.
func (d *deployer) status(id string) (string, error) {
	var out struct {
		Deployment struct {
			Status string `json:"status"`
		} `json:"deployment"`
	}
	err := d.call("query status($id: String!) { deployment(id: $id) { status } }", map[string]any{"id": id}, &out)
	return out.Deployment.Status, err
}

// deployed is the last update asked for on Railway, as kept in the data directory.
type deployed struct {
	SHA    string    `json:"sha"`
	Tree   string    `json:"tree"`
	Number int       `json:"number"` // 0 when it was not known
	Title  string    `json:"title"`
	ID     string    `json:"id"`      // the deploy at Railway
	At     time.Time `json:"at"`      // when it was asked for
	Going  bool      `json:"going"`   // not known to have ended
	Result *Result   `json:"result"`  // how it ended
	Live   time.Time `json:"live_at"` // when Railway first said it runs
}

func (r *railway) keep(last deployed) {
	r.mu.Lock()
	r.last = last
	r.mu.Unlock()
	saved, _ := json.Marshal(last)
	path := filepath.Join(folder(r.dataDir), "railway.json")
	err := os.MkdirAll(folder(r.dataDir), 0o700)
	if err == nil {
		err = os.WriteFile(path+".new", saved, 0o600)
	}
	if err == nil {
		err = os.Rename(path+".new", path)
	}
	if err != nil {
		log.Printf("could not note how the update stands: %v", err)
	}
}

func (r *railway) end(last deployed, ok bool, now time.Time, message string) {
	last.Going, last.Result = false, &Result{OK: ok, Message: message, At: now}
	log.Print(message)
	r.keep(last)
}

// recall reads what an earlier server asked for.
func (r *railway) recall() {
	saved, err := os.ReadFile(filepath.Join(folder(r.dataDir), "railway.json"))
	if err != nil {
		return
	}
	var last deployed
	if err := json.Unmarshal(saved, &last); err != nil {
		log.Printf("could not read how the last update stands: %v", err)
		return
	}
	r.last = last
}

// resume settles what an earlier server asked for. When this server is what was
// asked for, and is still up a little later, the update worked.
func (r *railway) resume() {
	last := r.last
	switch {
	case last.SHA != "" && !last.Result.ok() && r.is(last):
		time.Sleep(r.settle)
		if r.brought(last) {
			last.Tree = r.tree // still known by it after a deploy with another id
		}
		// An older server may have noted a merge's title. This one is what that
		// merge brought, so it can name itself.
		name := last.Title
		if name == "" || strings.HasPrefix(name, "Merge ") {
			name = fmt.Sprintf("Version %d: %s", number, title)
		}
		r.end(last, true, time.Now(), "Updated to: "+name)
	case last.Going:
		r.follow()
	}
}

func (r *Result) ok() bool { return r != nil && r.OK }

// is says whether this server is what that deploy was to bring. The server that
// asked had a lower number.
func (r *railway) is(d deployed) bool {
	return r.brought(d) || d.Number > 0 && d.Number == number
}

// brought says so by what no other program shares.
func (r *railway) brought(d deployed) bool {
	return d.SHA != "" && d.SHA == r.sha || r.tree != "" && d.Tree == r.tree || d.ID != "" && d.ID == r.deployment
}

// update asks Railway for the newest version. How that went is told in what
// current returns; an error is for a press that asks for nothing.
func (r *railway) update(now time.Time) error {
	r.updating.Lock()
	defer r.updating.Unlock()
	deployer := r.asker()
	if deployer == nil {
		return errors.New("the CRM has no Railway key; see the Update section under Setup")
	}
	if r.current().Asked != "" {
		return nil
	}
	r.checkNow(now) // the newest may be newer than the last look found
	r.mu.Lock()
	target, waiting, name := r.newest, r.seen.Newer != nil, ""
	if waiting {
		name = r.seen.Newer.Title
	}
	r.mu.Unlock()
	if !waiting {
		return errors.New("no newer version is known")
	}
	last := deployed{SHA: target.sha, Tree: target.tree, Number: target.number, Title: name, At: now}
	id, err := deployer.deploy(target.sha)
	if err != nil {
		if errors.As(err, new(refused)) {
			message := "Not updated: Railway refused, and said: " + err.Error()
			if strings.Contains(strings.ToLower(err.Error()), "authorized") {
				message += ". The key may be deleted, or of a kind that may not start an update. More, below, says what to do."
			}
			r.end(last, false, now, message)
		} else {
			r.end(last, false, now, "Railway gave no clear answer ("+err.Error()+"), so the update may or may not have started. See the Deployments tab on Railway.")
		}
		return nil
	}
	last.ID, last.Going = id, true
	r.keep(last)
	go r.follow()
	return nil
}

// follow waits for a deploy to end. When it works, Railway stops this server
// first, and the newer one says so.
func (r *railway) follow() {
	for {
		time.Sleep(r.followEvery)
		r.mu.Lock()
		last := r.last
		r.mu.Unlock()
		status, err := r.asker().statusOf(last.ID)
		if !r.step(last, status, err, time.Now()) {
			return
		}
	}
}

func (d *deployer) statusOf(id string) (string, error) {
	if d == nil {
		return "", errors.New("the Railway key is gone")
	}
	return d.status(id)
}

// step takes in what Railway says of a deploy, and says whether to ask again.
func (r *railway) step(last deployed, status string, err error, now time.Time) bool {
	const see = " See the Deployments tab on Railway."
	switch {
	case status == "FAILED":
		r.end(last, false, now, "Not updated: the newer version did not build or start on Railway."+see)
	case status == "CRASHED":
		r.end(last, false, now, "Not updated: the newer version stopped just after it started."+see)
	case status == "REMOVED" || status == "SKIPPED":
		r.end(last, false, now, "Not updated: the deploy was taken away or skipped on Railway."+see)
	case status == "NEEDS_APPROVAL":
		r.end(last, false, now, "Not updated yet: Railway waits for someone to approve the deploy."+see)
	case status == "SUCCESS" && last.Live.IsZero():
		last.Live = now
		r.keep(last)
		return true
	case status == "SUCCESS" && now.Sub(last.Live) > swapLimit:
		r.end(last, false, now, "Railway says the deploy worked, but this CRM is still the earlier version."+see)
	case now.Sub(last.At) > deployLimit && err != nil:
		r.end(last, false, now, "The CRM could not learn how the update ended: "+err.Error()+"."+see)
	case now.Sub(last.At) > deployLimit:
		r.end(last, false, now, "Not updated yet: the deploy has not ended after half an hour."+see)
	default:
		return true
	}
	return false
}
