package signin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

func TestTimeZone(t *testing.T) {
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true}, Register)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	do := func(method, path, token string, body any, want int) map[string]any {
		t.Helper()
		encoded, _ := json.Marshal(body)
		request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, recorder.Code, want, recorder.Body.String())
		}
		out := map[string]any{}
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		return out
	}
	const path = "/v1/auth/time-zone"
	register := func(email string) string {
		return do("POST", "/v1/auth/register", "", map[string]any{"email": email, "password": "a long enough passphrase", "org_name": "Acme"}, 201)["access_token"].(string)
	}
	one, two := register("one@example.com"), register("two@example.com")

	// Eastern until something is chosen, and the screens learn it as they start.
	if got := do("GET", path, one, nil, 200); got["zone"] != "America/New_York" || len(got["choices"].([]any)) != len(zoneChoices) {
		t.Fatalf("default: %v", got)
	}
	if got := do("GET", "/v1/auth/me", one, nil, 200)["time_zone"]; got != "America/New_York" {
		t.Fatalf("me: %v", got)
	}

	// A choice is one account's own.
	do("POST", path, one, map[string]any{"zone": "Asia/Tokyo"}, 200)
	if got := do("POST", path, one, map[string]any{"zone": "America/Los_Angeles"}, 200)["zone"]; got != "America/Los_Angeles" {
		t.Fatalf("saved: %v", got)
	}
	if got := do("GET", "/v1/auth/me", one, nil, 200)["time_zone"]; got != "America/Los_Angeles" {
		t.Fatalf("me after the choice: %v", got)
	}
	if got := do("GET", path, two, nil, 200)["zone"]; got != "America/New_York" {
		t.Fatalf("the other account: %v", got)
	}

	// Only a zone on the list, and only from a person.
	do("POST", path, one, map[string]any{"zone": "Mars/Olympus"}, 400)
	key := do("POST", "/v1/auth/keys", one, map[string]any{"name": "script"}, 201)["key"].(string)
	do("POST", path, key, map[string]any{"zone": "UTC"}, 403)
	do("GET", path, "", nil, 401)
}

func TestZoneChoicesAreReal(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range zoneChoices {
		if _, err := time.LoadLocation(c.Zone); err != nil {
			t.Error(err)
		}
		if seen[c.Zone] || seen[c.Label] && c.Zone != c.Label {
			t.Errorf("%s is there twice", c.Label)
		}
		seen[c.Zone], seen[c.Label] = true, true
	}
}
