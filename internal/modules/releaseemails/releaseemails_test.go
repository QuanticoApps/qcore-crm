package releaseemails

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

// list stands in for a real one, which tests must never post to.
type list struct {
	*httptest.Server
	got    []url.Values
	answer func(http.ResponseWriter)
}

func kept(w http.ResponseWriter) { w.WriteHeader(204) }

func newList(t *testing.T) *list {
	l := &list{answer: kept}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		l.got = append(l.got, r.PostForm)
		l.answer(w)
	}))
	t.Cleanup(l.Close)
	return l
}

type crm struct {
	t   *testing.T
	app *platform.App
}

func newCRM(t *testing.T, address string) crm {
	t.Helper()
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true}, signin.Register, Module(address))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	return crm{t, app}
}

func (c crm) call(token, method, path string, body map[string]string, want int) map[string]any {
	c.t.Helper()
	encoded, _ := json.Marshal(body)
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	c.app.ServeHTTP(recorder, request)
	if recorder.Code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, recorder.Code, want, recorder.Body)
	}
	out := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &out)
	return out
}

func (c crm) person(email string) string {
	c.t.Helper()
	return c.call("", "POST", "/v1/auth/register", map[string]string{
		"email": email, "password": "a long enough passphrase", "org_name": "Acme"}, 201)["access_token"].(string)
}

func (c crm) asked(token string, times int) (out []bool) {
	c.t.Helper()
	for range times {
		out = append(out, c.call(token, "POST", "/v1/release-emails/signed-in", nil, 200)["ask"].(bool))
	}
	return out
}

func TestAskedEveryThirdSignInUntilSignedUp(t *testing.T) {
	l := newList(t)
	c := newCRM(t, l.URL)
	ada, bob := c.person("ada@example.com"), c.person("bob@example.com")

	if got := c.asked(ada, 7); !reflect.DeepEqual(got, []bool{true, false, false, true, false, false, true}) {
		t.Fatalf("asked at %v", got)
	}
	if len(l.got) != 0 {
		t.Fatalf("sent before anyone pressed Sign up: %v", l.got)
	}
	if v := c.call(ada, "GET", "/v1/release-emails", nil, 200); v["on"] != true || v["email"] != "" || v["suggest"] != "ada@example.com" {
		t.Fatalf("before signing up: %v", v)
	}
	if v := c.call(ada, "POST", "/v1/release-emails", map[string]string{"email": " News@Example.com "}, 200); v["email"] != "news@example.com" {
		t.Fatalf("signed up as %v", v)
	}
	if want := []url.Values{{listField: {"news@example.com"}}}; !reflect.DeepEqual(l.got, want) {
		t.Fatalf("the list got %v, want only the address: %v", l.got, want)
	}
	if v := c.call(ada, "POST", "/v1/release-emails", map[string]string{"email": "other@example.com"}, 200); v["email"] != "news@example.com" || len(l.got) != 1 {
		t.Fatalf("signing up twice: %v, sent %d", v, len(l.got))
	}
	if got := c.asked(ada, 6); slices.Contains(got, true) {
		t.Fatalf("asked again after signing up: %v", got)
	}
	// Each person is asked for themself.
	if got := c.asked(bob, 1); !got[0] {
		t.Fatal("the second person was not asked")
	}
}

func TestOnlyAConfirmedSignupCounts(t *testing.T) {
	l := newList(t)
	c := newCRM(t, l.URL)
	ada := c.person("ada@example.com")
	try := func(email string, want int) {
		t.Helper()
		c.call(ada, "POST", "/v1/release-emails", map[string]string{"email": email}, want)
		if v := c.call(ada, "GET", "/v1/release-emails", nil, 200); v["email"] != "" {
			t.Fatalf("marked as signed up: %v", v)
		}
	}
	try("ada at example", 400)
	try("", 400)
	if len(l.got) != 0 {
		t.Fatalf("a bad address was sent: %v", l.got)
	}
	l.answer = func(w http.ResponseWriter) { w.Header().Set("Location", "/elsewhere"); w.WriteHeader(302) }
	try("ada@example.com", 502)
	l.answer = func(w http.ResponseWriter) { w.WriteHeader(500) }
	try("ada@example.com", 502)
	l.Close() // as with no way out to the internet
	for range triesAnHour - 2 {
		try("ada@example.com", 502)
	}
	try("ada@example.com", 429)
}

func TestKeysAndTurningItOff(t *testing.T) {
	l := newList(t)
	c := newCRM(t, l.URL)
	ada := c.person("ada@example.com")
	key := c.call(ada, "POST", "/v1/auth/keys", map[string]string{"name": "script"}, 201)["key"].(string)
	c.call(key, "POST", "/v1/release-emails", map[string]string{"email": "ada@example.com"}, 403)
	c.call("", "GET", "/v1/release-emails", nil, 401)

	// Not set is off, the same as off.
	for _, setting := range []string{"", "off"} {
		off := newCRM(t, Address(setting))
		ada = off.person("ada@example.com")
		if v := off.call(ada, "POST", "/v1/release-emails/signed-in", nil, 200); v["on"] != false || v["ask"] != false {
			t.Fatalf("set to %q, yet: %v", setting, v)
		}
		off.call(ada, "POST", "/v1/release-emails", map[string]string{"email": "ada@example.com"}, 403)
	}

	for setting, want := range map[string]string{"": "", " off ": "", "false": "", "https://x.example/f": "https://x.example/f"} {
		if got := Address(setting); got != want {
			t.Errorf("Address(%q) = %q, want %q", setting, got, want)
		}
	}
}
