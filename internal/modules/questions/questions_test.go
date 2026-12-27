package questions

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

// setUp starts a CRM that sends questions to address, and signs a person in.
func setUp(t *testing.T, address string) (call func(token, method, path string, body map[string]string, want int) map[string]any, token string) {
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
	call = func(token, method, path string, body map[string]string, want int) map[string]any {
		t.Helper()
		encoded, _ := json.Marshal(body)
		request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, recorder.Code, want, recorder.Body)
		}
		out := map[string]any{}
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		return out
	}
	token = call("", "POST", "/v1/auth/register", map[string]string{
		"email": "ada@example.com", "password": "a long enough passphrase", "org_name": "Acme"}, 201)["access_token"].(string)
	return call, token
}

func asked(changes map[string]string) map[string]string {
	body := map[string]string{"kind": "question", "message": " How do I import?\nThanks ", "email": "Ada@Example.com", "version": "abc1234"}
	maps.Copy(body, changes)
	return body
}

func TestOnlyTheFormIsSent(t *testing.T) {
	var got []url.Values
	status := 204
	makers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = append(got, r.PostForm)
		w.WriteHeader(status)
	}))
	defer makers.Close()
	call, ada := setUp(t, makers.URL)

	if v := call(ada, "GET", "/v1/questions", nil, 200); v["on"] != true || v["suggest"] != "ada@example.com" || v["contact"] != "hi@quanticocrm.com" {
		t.Fatalf("the form starts with %v", v)
	}
	for _, bad := range []map[string]string{{"message": " \n"}, {"message": strings.Repeat("é", maxMessage+1)},
		{"email": "ada at example"}, {"kind": "spam"}, {"version": strings.Repeat("v", maxVersion+1)}} {
		call(ada, "POST", "/v1/questions", asked(bad), 400)
	}
	if len(got) != 0 {
		t.Fatalf("a form that is not right was sent: %v", got)
	}
	call(ada, "POST", "/v1/questions", asked(nil), 200)
	want := url.Values{"kind": {"question"}, "message": {"How do I import?\nThanks"}, "email": {"ada@example.com"}, "version": {"abc1234"}}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("sent %v, want only %v", got, want)
	}

	status = 500
	if v := call(ada, "POST", "/v1/questions", asked(nil), 502); !strings.Contains(v["error"].(string), "hi@quanticocrm.com") {
		t.Fatalf("no address to write to instead: %v", v)
	}
	makers.Close() // as with no way out to the internet
	for range sendsAnHour - 2 {
		call(ada, "POST", "/v1/questions", asked(nil), 502)
	}
	call(ada, "POST", "/v1/questions", asked(nil), 429)
}

func TestKeysAndTurningItOff(t *testing.T) {
	call, ada := setUp(t, "")
	if v := call(ada, "GET", "/v1/questions", nil, 200); v["on"] != false {
		t.Fatalf("turned off, yet: %v", v)
	}
	call(ada, "POST", "/v1/questions", asked(nil), 403)

	call, ada = setUp(t, "http://127.0.0.1:1") // nothing answers there
	key := call(ada, "POST", "/v1/auth/keys", map[string]string{"name": "script"}, 201)["key"].(string)
	call(key, "POST", "/v1/questions", asked(nil), 403)
	call("", "GET", "/v1/questions", nil, 401)
}
