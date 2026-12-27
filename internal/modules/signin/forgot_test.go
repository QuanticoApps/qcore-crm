package signin

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

const oldPassword, newPassword = "a long enough passphrase", "a brand new passphrase"

// sender stands in for the makers' program. ready is what it answers a GET.
type sender struct {
	*httptest.Server
	ready int
	asked chan string // one for each GET, with what came along
	sent  chan url.Values
}

type crm struct {
	t       *testing.T
	app     *platform.App
	dir     string
	access  string // ada's first sign-in
	address string // the visitor's
}

func forgetful(t *testing.T, on bool) (*crm, *sender) {
	t.Helper()
	defer func(cost int) { t.Cleanup(func() { bcryptCost = cost }) }(bcryptCost)
	bcryptCost = 4
	s := &sender{ready: 204, asked: make(chan string, 50), sent: make(chan url.Values, 50)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			s.asked <- r.URL.RawQuery
			w.WriteHeader(s.ready)
			return
		}
		_ = r.ParseForm()
		s.sent <- r.PostForm
		w.WriteHeader(204)
	}))
	t.Cleanup(s.Close)
	c := &crm{t: t, dir: t.TempDir(), address: "192.0.2.1:1"}
	manager, err := tenant.NewManager(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	config := platform.Config{DataDir: c.dir}
	if on {
		config.ResetEmails = s.URL + "/reset"
	}
	if c.app, err = platform.New(manager, config, Register); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clock = time.Now; _ = c.app.Close(); _ = manager.Close() })
	c.access = c.do("POST", "register", "", map[string]string{"email": "ada@example.com", "password": oldPassword, "org_name": "Acme"}, 201)["access_token"].(string)
	return c, s
}

func (c *crm) do(method, path, token string, body map[string]string, want int) map[string]any {
	c.t.Helper()
	encoded, _ := json.Marshal(body)
	request := httptest.NewRequest(method, "/v1/auth/"+path, bytes.NewReader(encoded))
	request.RemoteAddr = c.address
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

// ask asks for a code and gives the request it goes with.
func (c *crm) ask(email string) string {
	c.t.Helper()
	return c.do("POST", "forgot", "", map[string]string{"email": email}, 200)["request"].(string)
}

func (c *crm) use(request, code, password string, want int) map[string]any {
	c.t.Helper()
	return c.do("POST", "reset", "", map[string]string{"request": request, "code": code, "new_password": password}, want)
}

func (s *sender) code(t *testing.T) string {
	t.Helper()
	select {
	case form := <-s.sent:
		if want := (url.Values{"email": {"ada@example.com"}, "code": form["code"]}); !reflect.DeepEqual(form, want) || len(form.Get("code")) != 8 {
			t.Fatalf("sent %v, want only the address and eight digits", form)
		}
		return form.Get("code")
	case <-time.After(5 * time.Second):
		t.Fatal("no code was sent")
		return ""
	}
}

func (s *sender) quiet(t *testing.T) {
	t.Helper()
	select {
	case form := <-s.sent:
		t.Fatalf("something was sent: %v", form)
	case <-time.After(200 * time.Millisecond):
	}
}

func wrong(code string) string {
	if code[0] == '0' {
		return "1" + code[1:]
	}
	return "0" + code[1:]
}

func TestAnEmailedCodeSetsANewPassword(t *testing.T) {
	c, s := forgetful(t, true)
	request := c.ask(" Ada@Example.com ")
	code := s.code(t)
	c.use(request, code, "short", 400) // uses no try and keeps the code
	fresh := c.use(request, code[:4]+" "+code[4:], newPassword, 200)["access_token"].(string)
	c.do("GET", "me", fresh, nil, 200)
	c.do("GET", "me", c.access, nil, 401) // signed out everywhere else
	c.do("POST", "login", "", map[string]string{"email": "ada@example.com", "password": oldPassword}, 401)
	c.do("POST", "login", "", map[string]string{"email": "ada@example.com", "password": newPassword}, 200)
	c.use(request, code, "yet another passphrase", 400) // once
}

func TestACodeStopsWorking(t *testing.T) {
	c, s := forgetful(t, true)
	request := c.ask("ada@example.com")
	code := s.code(t)
	c.use("", code, newPassword, 400)
	c.use(randomToken(), code, newPassword, 400) // only the page that asked can use it
	for range codeTries {
		c.use(request, wrong(code), newPassword, 400)
	}
	c.use(request, code, newPassword, 400) // too many tries

	// Another person's guesses leave the owner's own request alone, but time does not.
	c.address = "192.0.2.2:1"
	request = c.ask("ada@example.com")
	code = s.code(t)
	clock = func() time.Time { return time.Now().Add(codeFor) }
	c.use(request, code, newPassword, 400)
	clock = time.Now

	// A password changed another way cancels it.
	request = c.ask("ada@example.com")
	code = s.code(t)
	c.do("POST", "password", c.access, map[string]string{"current_password": oldPassword, "new_password": newPassword}, 200)
	c.use(request, code, "yet another passphrase", 400)
}

func TestNobodyLearnsWhoHasAnAccount(t *testing.T) {
	c, s := forgetful(t, true)
	stranger := c.ask("nobody@example.com")
	s.quiet(t)
	if len(<-s.asked) != 0 {
		t.Fatal("the sender was told who it is about")
	}
	owner := c.ask("ada@example.com")
	code := s.code(t)
	if len(stranger) != len(owner) {
		t.Fatalf("the answers differ: %q, %q", stranger, owner)
	}
	if a, b := c.use(stranger, code, newPassword, 400), c.use(owner, wrong(code), newPassword, 400); !reflect.DeepEqual(a, b) {
		t.Fatalf("the answers differ: %v, %v", a, b)
	}
	// The limit for one address, and a sender with no emails left, answer the same too.
	c.address = "192.0.2.2:1"
	for _, email := range []string{"nobody@example.com", "ada@example.com"} {
		for range codesAnHour - 1 {
			c.ask(email)
			if email == "ada@example.com" {
				s.code(t)
			}
		}
		c.do("POST", "forgot", "", map[string]string{"email": email}, 429)
	}
	s.ready = 429
	for _, email := range []string{"new@example.com", "ada@example.com"} {
		if v := c.do("POST", "forgot", "", map[string]string{"email": email}, 502); !strings.Contains(v["error"].(string), "Reset it yourself") {
			t.Fatalf("no other way is named: %v", v)
		}
	}
	c.do("POST", "forgot", "", map[string]string{"email": "not an address"}, 400)
}

func TestResetEmailsTurnedOff(t *testing.T) {
	c, s := forgetful(t, false)
	if v := c.do("GET", "forgot", "", nil, 200); v["on"] != false || v["makers"] != false {
		t.Fatalf("turned off, yet: %v", v)
	}
	c.do("POST", "forgot", "", map[string]string{"email": "ada@example.com"}, 403)
	s.quiet(t)
	if len(s.asked) != 0 {
		t.Fatal("the sender was asked")
	}
}

func TestResetUnlocksAndNothingReadableIsStored(t *testing.T) {
	c, s := forgetful(t, true)
	for range maxFailures {
		c.do("POST", "login", "", map[string]string{"email": "ada@example.com", "password": "not the password"}, 401)
	}
	c.do("POST", "login", "", map[string]string{"email": "ada@example.com", "password": oldPassword}, 429)
	request := c.ask("ada@example.com")
	code := s.code(t)
	var stored string
	if err := c.app.Global().View(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT request_hash || code_hash FROM m_signin_resets`).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	// The code alone, hashed, would be found by trying all of them.
	if strings.Contains(stored, request) || strings.Contains(stored, code) || strings.Contains(stored, hashToken(code)) {
		t.Fatal("the store gives the code away")
	}
	c.use(request, code, newPassword, 200)
	c.do("POST", "login", "", map[string]string{"email": "ada@example.com", "password": newPassword}, 200)
}
