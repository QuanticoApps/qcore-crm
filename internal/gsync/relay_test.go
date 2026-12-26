package gsync

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeRelay stands in for the sign-in relay: it holds the Google secret,
// hands a sign-in only to the server that knows the verifier, and renews.
type fakeRelay struct {
	server    *httptest.Server
	challenge string // from the last /start link
	refreshes int
	refuse    string // an error word to answer /refresh with
	saw       []string
}

func (r *fakeRelay) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	var ask map[string]string
	_ = json.NewDecoder(request.Body).Decode(&ask)
	r.saw = append(r.saw, request.URL.Path)
	answer := func(status int, value map[string]any) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(value)
	}
	switch request.URL.Path {
	case "/token":
		sum := sha256.Sum256([]byte(ask["verifier"]))
		if ask["code"] != "sealed-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != r.challenge {
			answer(http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		answer(http.StatusOK, map[string]any{"access_token": "at", "refresh_token": "RELAY-REFRESH", "expires_in": 3600, "scope": scopeGmail})
	case "/refresh":
		r.refreshes++
		if r.refuse != "" || ask["refresh_token"] != "RELAY-REFRESH" {
			answer(http.StatusBadRequest, map[string]any{"error": r.refuse})
			return
		}
		answer(http.StatusOK, map[string]any{"access_token": "at-renewed", "expires_in": 3600, "scope": scopeGmail})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// relayFixture is a server with no Google keys of its own and a relay.
func relayFixture(t *testing.T) (*fixture, *fakeRelay) {
	f := newFixture(t)
	relay := &fakeRelay{}
	relay.server = httptest.NewServer(relay)
	t.Cleanup(relay.server.Close)
	f.syncer.config.ClientID, f.syncer.config.ClientSecret, f.syncer.config.Relay = "", "", relay.server.URL
	return f, relay
}

// begin presses Connect and gives the state, as the browser would carry it.
func (f *fixture) begin(relay *fakeRelay) string {
	f.t.Helper()
	link, err := f.syncer.ConnectURL(f.ctx, "acme")
	must(f.t, err)
	parsed, err := url.Parse(link)
	must(f.t, err)
	query := parsed.Query()
	if !strings.HasPrefix(link, relay.server.URL+"/start?") || query.Get("return") != "http://qcore.test"+CallbackPath ||
		len(query.Get("challenge")) != 43 || strings.Contains(link, "client_id") {
		f.t.Fatalf("connect link = %s", link)
	}
	relay.challenge = query.Get("challenge")
	return query.Get("state")
}

func TestSignInThroughTheRelay(t *testing.T) {
	f, relay := relayFixture(t)
	if from, id, _ := f.syncer.Keys(f.ctx, "acme"); from != "relay" || id != "" {
		t.Fatalf("keys = %q %q", from, id)
	}
	email, err := f.syncer.Finish(f.ctx, f.begin(relay), "sealed-code")
	must(t, err)
	if email != me || f.google.client != "" {
		t.Fatalf("connected %q; google was asked directly as %q", email, f.google.client)
	}

	// A sign-in that is due is renewed by the relay, and mail still arrives.
	f.contact("c1", "ada@lovelace.io")
	f.sync()
	must(t, f.syncer.state.saveAccessToken(f.ctx, "acme", me, "at", time.Now().Add(-time.Minute)))
	f.deliver("101", gmailBody("m1", "ada@lovelace.io", me, "Hello", "hi"))
	f.sync()
	if relay.refreshes != 1 || len(f.all("communications")) != 1 || f.google.client != "" {
		t.Fatalf("renewals = %d emails = %d google asked directly as %q", relay.refreshes, len(f.all("communications")), f.google.client)
	}
}

func TestOnlyTheServerThatBeganCanCollect(t *testing.T) {
	f, relay := relayFixture(t)
	state := f.begin(relay)
	relay.challenge = "someone-elses"
	if _, err := f.syncer.Finish(f.ctx, state, "sealed-code"); !errors.Is(err, ErrBadSignIn) {
		t.Fatalf("err = %v", err)
	}
	// Saying no at Google comes back with no code.
	if _, err := f.syncer.Finish(f.ctx, f.begin(relay), ""); !errors.Is(err, ErrBadSignIn) {
		t.Fatalf("err = %v", err)
	}
}

func TestRelayTroubleIsToldApart(t *testing.T) {
	f, relay := relayFixture(t)
	_, err := f.syncer.Finish(f.ctx, f.begin(relay), "sealed-code")
	must(t, err)
	f.sync()
	expire := func() {
		must(t, f.syncer.state.saveAccessToken(f.ctx, "acme", me, "at", time.Now().Add(-time.Minute)))
	}

	// The relay is down: the mailbox waits, it is not disconnected.
	expire()
	f.syncer.config.Relay = "http://127.0.0.1:1"
	got := f.sync()[0]
	if got.NeedsReconnect || !strings.Contains(got.Sources[0].LastError, "relay could not be reached") || strings.Contains(got.Sources[0].LastError, "127.0.0.1") {
		t.Fatalf("relay down = %+v", got)
	}
	// Google withdrew the sign-in: the relay passes the word on.
	f.syncer.config.Relay = relay.server.URL
	relay.refuse = "invalid_grant"
	if got := f.sync()[0]; !got.NeedsReconnect {
		t.Fatalf("withdrawn = %+v", got)
	}
}

func TestOwnKeysWinOverTheRelay(t *testing.T) {
	f, relay := relayFixture(t)
	must(t, f.syncer.SetKeys(f.ctx, "acme", "typed-id", "typed-secret"))
	if from, _, _ := f.syncer.Keys(f.ctx, "acme"); from != "screen" {
		t.Fatalf("keys = %q", from)
	}
	f.connect()
	if f.google.client != "typed-id/typed-secret" || len(relay.saw) != 0 {
		t.Fatalf("google saw %q, relay saw %v", f.google.client, relay.saw)
	}
	must(t, f.syncer.ForgetKeys(f.ctx, "acme"))
	if from, _, _ := f.syncer.Keys(f.ctx, "acme"); from != "relay" {
		t.Fatalf("after forgetting keys = %q", from)
	}
}

func TestRelayMustBeHTTPS(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://connect.example.com": true, "https://connect.example.com/": true, "http://localhost:8787": true,
		"http://connect.example.com": false, "connect.example.com": false,
	} {
		syncer, err := New(Config{Relay: address, DataDir: t.TempDir()}, nil)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", address, err)
		}
		if syncer != nil {
			syncer.Close()
		}
	}
}
