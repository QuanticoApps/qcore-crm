package signin

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

func TestTheCapCountsGuessesNotSignedInRequestsAndSignOutsAreLogged(t *testing.T) {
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
	var logged, everything bytes.Buffer
	log.SetOutput(io.MultiWriter(&logged, &everything))
	t.Cleanup(func() { clock = time.Now; log.SetOutput(os.Stderr); _ = app.Close(); _ = manager.Close() })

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
	const password = "a long enough passphrase"
	account := map[string]any{"email": "owner@example.com", "password": password, "org_name": "Acme"}
	wrong := map[string]any{"email": "owner@example.com", "password": "not the password"}
	nextMinute := func() { now = now.Add(61 * time.Second) }
	session := do("POST", "/v1/auth/register", "", account, 201)
	access := session["access_token"].(string)

	// What the screens ask while signed in is never counted, however often.
	nextMinute()
	for range 3 * authLimit {
		do("GET", "/v1/auth/me", access, nil, 200)
		do("GET", "/v1/auth/keys", access, nil, 200)
		do("GET", "/v1/auth/signout-time", access, nil, 200)
	}
	do("POST", "/v1/auth/login", "", account, 200)

	// Sign-ins are: the cap still stops the one after the last allowed, right password or not.
	nextMinute()
	for range 5 {
		do("POST", "/v1/auth/login", "", wrong, 401)
	}
	for range authLimit - 5 {
		do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": "qr_nothing"}, 401)
	}
	do("POST", "/v1/auth/login", "", account, 429)
	do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": session["refresh_token"]}, 429)
	do("POST", "/v1/auth/register", "", account, 429)
	do("POST", "/v1/auth/password", access, map[string]any{"current_password": "a guess", "new_password": password + " 2"}, 429)
	// The person already signed in is not shut out while the cap is on.
	do("GET", "/v1/auth/me", access, nil, 200)
	do("GET", "/v1/auth/keys", access, nil, 200)

	// Each way a sign-in ends leaves one line in the log, with its reason.
	lines := func() string { defer logged.Reset(); return logged.String() }
	lines()
	nextMinute()
	do("POST", "/v1/auth/logout", access, nil, 200)
	if got := lines(); !strings.Contains(got, "signin: signed out owner@example.com: Sign out was pressed") {
		t.Fatalf("log after Sign out: %q", got)
	}
	idle := do("POST", "/v1/auth/login", "", account, 200)
	now = now.Add(31 * time.Minute)
	do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": idle["refresh_token"]}, 401)
	if got := lines(); !strings.Contains(got, "signin: signed out owner@example.com: after 30 minutes without use") {
		t.Fatalf("log after 31 unused minutes: %q", got)
	}
	// The other tab asks to renew the sign-in that has just ended.
	do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": idle["refresh_token"]}, 401)
	if got := lines(); !strings.Contains(got, "signin: refused a renewal: that sign-in is not there") || strings.Contains(got, "signed out") {
		t.Fatalf("log for the second tab: %q", got)
	}
	twice := do("POST", "/v1/auth/login", "", account, 200)
	do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": twice["refresh_token"]}, 200)
	do("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": twice["refresh_token"]}, 401)
	if got := lines(); !strings.Contains(got, "its renewal was used a second time") {
		t.Fatalf("log after a renewal was used twice: %q", got)
	}
	changing := do("POST", "/v1/auth/login", "", account, 200)
	do("POST", "/v1/auth/password", changing["access_token"].(string), map[string]any{"current_password": password, "new_password": password + " 2"}, 200)
	if got := lines(); !strings.Contains(got, "signin: signed out owner@example.com: the password was changed") {
		t.Fatalf("log after a password change: %q", got)
	}
	// Nothing secret reaches the log.
	all := everything.String()
	for _, secret := range []string{password, access, idle["refresh_token"].(string), twice["refresh_token"].(string)} {
		if strings.Contains(all, secret) {
			t.Fatalf("the log holds a password or a token: %q", all)
		}
	}
}
