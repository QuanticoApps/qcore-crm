package signin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

func TestTheOwnersAccountIsMadeOnceAndClosesSignUp(t *testing.T) {
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir}, Register)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	ctx := context.Background()
	post := func(path string, body map[string]any) int {
		encoded, _ := json.Marshal(body)
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, httptest.NewRequest("POST", path, bytes.NewReader(encoded)))
		return recorder.Code
	}

	if password, exists, err := MakeOwner(ctx, app, ""); password != "" || exists || err != nil {
		t.Fatalf("no email: got %q, %v, %v", password, exists, err)
	}
	if _, _, err := MakeOwner(ctx, app, "not an email"); err == nil {
		t.Fatal("a bad email was taken")
	}
	password, exists, err := MakeOwner(ctx, app, " Owner@Example.com ")
	if password == "" || !exists || err != nil {
		t.Fatalf("first start: got %q, %v, %v", password, exists, err)
	}
	if code := post("/v1/auth/login", map[string]any{"email": "owner@example.com", "password": password}); code != 200 {
		t.Fatalf("sign-in with the temporary password: status %d", code)
	}
	stranger := map[string]any{"email": "stranger@example.com", "password": "a long enough passphrase", "org_name": "Mine now"}
	if code := post("/v1/auth/register", stranger); code != 403 {
		t.Fatalf("a stranger's sign-up: status %d, want 403", code)
	}
	for _, email := range []string{"owner@example.com", "other@example.com"} {
		if again, exists, err := MakeOwner(ctx, app, email); again != "" || !exists || err != nil {
			t.Fatalf("second start as %s: got %q, %v, %v", email, again, exists, err)
		}
	}
	if code := post("/v1/auth/login", map[string]any{"email": "owner@example.com", "password": password}); code != 200 {
		t.Fatalf("the first password after a second start: status %d", code)
	}
	if code := post("/v1/auth/login", map[string]any{"email": "other@example.com", "password": password}); code != 401 {
		t.Fatalf("a second account was made: status %d", code)
	}
}
