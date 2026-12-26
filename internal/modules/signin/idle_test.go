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

func TestSignoutTime(t *testing.T) {
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true}, Register)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now; _ = app.Close(); _ = manager.Close() })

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
	account := map[string]any{"email": "owner@example.com", "password": "a long enough passphrase", "org_name": "Acme"}
	signIn := func() (string, string) {
		t.Helper()
		s := do("POST", "/v1/auth/login", "", account, 200)
		return s["access_token"].(string), s["refresh_token"].(string)
	}
	refresh := func(token string, want int) map[string]any {
		t.Helper()
		return do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": token}, want)
	}
	do("POST", "/v1/auth/register", "", account, 201)

	// With nothing chosen it is 30 minutes, and the refusal says why.
	access, renew := signIn()
	if got := do("GET", "/v1/auth/signout-time", access, nil, 200); got["minutes"] != float64(30) || len(got["choices"].([]any)) != len(idleChoices) {
		t.Fatalf("default: %v", got)
	}
	now = now.Add(29 * time.Minute)
	do("GET", "/v1/auth/me", access, nil, 200)
	now = now.Add(31 * time.Minute)
	do("GET", "/v1/auth/me", access, nil, 401)
	if got := refresh(renew, 401)["error"]; got != "You were signed out after 30 minutes without use." {
		t.Fatalf("idle reason: %v", got)
	}

	// The 30-minute default still ends a sign-in after a day of steady use.
	access, renew = signIn()
	for i := 0; i < 49; i++ {
		now = now.Add(29 * time.Minute)
		do("GET", "/v1/auth/me", access, nil, 200)
	}
	now = now.Add(29 * time.Minute)
	do("GET", "/v1/auth/me", access, nil, 401)
	if got := refresh(renew, 401)["error"]; got != "You were signed out because you last signed in more than 1 day ago." {
		t.Fatalf("day reason: %v", got)
	}

	// Only the times offered are taken, and only from a person.
	access, renew = signIn()
	do("POST", "/v1/auth/signout-time", access, map[string]any{"minutes": 45}, 400)
	key := do("POST", "/v1/auth/keys", access, map[string]any{"name": "script"}, 201)["key"].(string)
	do("POST", "/v1/auth/signout-time", key, map[string]any{"minutes": 43200}, 403)

	// A week really is a week: the sign-in made before the change holds for it too.
	if got := do("POST", "/v1/auth/signout-time", access, map[string]any{"minutes": 10080}, 200); got["minutes"] != float64(10080) {
		t.Fatalf("saved: %v", got)
	}
	now = now.Add(6*24*time.Hour + 23*time.Hour)
	do("GET", "/v1/auth/me", access, nil, 200)
	now = now.Add(2 * time.Hour) // a week since sign-in
	do("GET", "/v1/auth/me", access, nil, 401)
	refresh(renew, 401)

	// A new sign-in sits unused for almost a week, and its refresh token lasts as long.
	access, renew = signIn()
	now = now.Add(6*24*time.Hour + 23*time.Hour)
	do("GET", "/v1/auth/me", access, nil, 200)
	access = refresh(renew, 200)["access_token"].(string)
	do("GET", "/v1/auth/me", access, nil, 200)
	do("GET", "/v1/auth/me", key, nil, 200)

	// Choosing a shorter time applies at once.
	do("POST", "/v1/auth/signout-time", access, map[string]any{"minutes": 30}, 200)
	now = now.Add(31 * time.Minute)
	do("GET", "/v1/auth/me", access, nil, 401)
}
