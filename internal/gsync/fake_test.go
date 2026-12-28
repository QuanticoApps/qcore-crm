package gsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/modules/rules"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/tenant"
)

const me = "sam@ourco.com"

// fakeGoogle stands in for Google; tests set what each path answers.
type fakeGoogle struct {
	mutex   sync.Mutex
	answers map[string]any // path (plus "?pageToken=x" when paged) -> body, an int status, or a handler
	scope   string
	revoked int
	client  string // client_id and client_secret of the last token request
	granted string // the client the sign-in was given to; no other may renew it
	search  string // q of the last message list
	server  *httptest.Server
}

func (f *fakeGoogle) set(path string, answer any) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.answers[path] = answer
}

func (f *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	switch r.URL.Path {
	case "/token":
		f.client = r.PostFormValue("client_id") + "/" + r.PostFormValue("client_secret")
		// Like Google, a sign-in is renewed only for the app it was given to.
		if r.PostFormValue("grant_type") == "refresh_token" {
			if f.client != f.granted || r.PostFormValue("refresh_token") != "SECRET-REFRESH" {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
		} else {
			f.granted = f.client
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "SECRET-REFRESH", "expires_in": 3600, "scope": f.scope})
		return
	case "/revoke":
		f.revoked++
		return
	}
	key := r.URL.Path
	if key == "/gmail/v1/users/me/messages" {
		f.search = r.URL.Query().Get("q")
	}
	if page := r.URL.Query().Get("pageToken"); page != "" {
		key += "?pageToken=" + page
	}
	switch answer := f.answers[key].(type) {
	case nil:
		w.WriteHeader(http.StatusNotFound)
	case int:
		w.WriteHeader(answer)
	case http.HandlerFunc:
		answer(w, r)
	default:
		json.NewEncoder(w).Encode(answer)
	}
}

type fixture struct {
	t       *testing.T
	ctx     context.Context
	google  *fakeGoogle
	syncer  *Syncer
	manager *tenant.Manager
	records *records.Service
	dataDir string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	google := &fakeGoogle{answers: map[string]any{}, scope: scopeGmail}
	google.answers["/gmail/v1/users/me/profile"] = map[string]any{"emailAddress": me, "historyId": "100"}
	google.answers["/gmail/v1/users/me/history"] = map[string]any{"historyId": "100"} // nothing new
	google.server = httptest.NewServer(google)
	t.Cleanup(google.server.Close)

	dataDir := t.TempDir()
	manager, err := tenant.NewManager(dataDir)
	must(t, err)
	t.Cleanup(func() { manager.Close() })
	ctx := context.Background()
	_, err = manager.Provision(ctx, "acme", "sqlite")
	must(t, err)
	// The built-in tabs are in place, as the server has them.
	app, err := platform.New(manager, platform.Config{DataDir: dataDir}, objects.Register, rules.Register)
	must(t, err)
	t.Cleanup(func() { app.Close() })
	opened, err := app.Tenant(ctx, "acme")
	must(t, err)
	must(t, app.Setup(ctx, opened))
	service := opened.Records
	syncer, err := New(Config{ClientID: "id", ClientSecret: "secret", PublicURL: "http://qcore.test", Endpoint: google.server.URL, DataDir: dataDir}, manager)
	must(t, err)
	t.Cleanup(func() { syncer.Close() })
	return &fixture{t: t, ctx: ctx, google: google, syncer: syncer, manager: manager, records: service, dataDir: dataDir}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) state() string {
	f.t.Helper()
	link, err := f.syncer.ConnectURL(f.ctx, "acme")
	must(f.t, err)
	parsed, err := url.Parse(link)
	must(f.t, err)
	return parsed.Query().Get("state")
}

func (f *fixture) connect() {
	f.t.Helper()
	_, err := f.syncer.Finish(f.ctx, f.state(), "code")
	must(f.t, err)
}
