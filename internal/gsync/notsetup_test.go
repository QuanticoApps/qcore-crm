package gsync_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

// A server with no Google keys still tells the screen which redirect URI to
// register, so the Gmail tab can show the steps.
func TestNotSetUpNamesTheRedirectURI(t *testing.T) {
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true},
		modules.All(gsync.Config{DataDir: dir, PublicURL: "https://crm.example.com/"})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	var raw string
	want := 2
	send := func(method, path, token, body string) map[string]any {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		raw = recorder.Body.String()
		if recorder.Code/100 != want {
			t.Fatalf("%s %s: status %d: %s", method, path, recorder.Code, recorder.Body.String())
		}
		out := map[string]any{}
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		return out
	}
	session := send(http.MethodPost, "/v1/auth/register", "",
		`{"email":"owner@example.com","password":"a long enough passphrase","org_name":"Acme"}`)
	token := session["access_token"].(string)
	google := "/v1/t/" + session["tenant_id"].(string) + "/google"
	status := send(http.MethodGet, google, token, "")
	if status["configured"] != false || status["redirect_uri"] != "https://crm.example.com"+gsync.CallbackPath {
		t.Fatalf("status = %v", status)
	}

	// Keys typed into the screen turn sync on without a restart, and the
	// secret is never sent back.
	key := send(http.MethodPost, "/v1/auth/keys", token, `{"name":"script"}`)["key"].(string)
	keys := `{"client_id":"typed-id","client_secret":"typed-secret"}`
	want = 4
	send(http.MethodPut, google+"/keys", key, keys)
	send(http.MethodPut, google+"/keys", token, `{"client_id":"typed-id"}`)
	want = 5
	send(http.MethodPost, google+"/connect", token, "")
	want = 2
	send(http.MethodPut, google+"/keys", token, keys)
	status = send(http.MethodGet, google, token, "")
	if status["configured"] != true || status["keys"] != "screen" || status["client_id"] != "typed-id" || strings.Contains(raw, "typed-secret") {
		t.Fatalf("status = %s", raw)
	}
	// Typed keys can be dropped again, but not by a script's key.
	want = 4
	send(http.MethodDelete, google+"/keys", key, "")
	want = 2
	send(http.MethodDelete, google+"/keys", token, "")
	if status = send(http.MethodGet, google, token, ""); status["configured"] != false || status["relay"] != "" {
		t.Fatalf("after dropping keys = %s", raw)
	}
	send(http.MethodPut, google+"/keys", token, keys)
	link, _ := send(http.MethodPost, google+"/connect", token, "")["url"].(string)
	if !strings.Contains(link, "client_id=typed-id") || strings.Contains(link, "typed-secret") {
		t.Fatalf("connect link = %s", link)
	}
}
