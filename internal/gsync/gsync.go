package gsync

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/tenant"
)

// Config is how the server reaches Google. The client ID and secret are the
// operator's own Google OAuth app; left empty, each tenant types its own
// into the Gmail screen.
type Config struct {
	ClientID     string
	ClientSecret string
	PublicURL    string // where browsers reach this qcore
	Relay        string // a sign-in relay that holds a shared Google app, if the operator trusts one
	Endpoint     string // stand-in for Google, for tests only
	DataDir      string
}

// Syncer connects Google mailboxes to tenants and copies them in.
type Syncer struct {
	config  Config
	urls    endpoints
	manager *tenant.Manager
	state   *stateStore
	client  *http.Client
	locks   sync.Map // tenant/email -> *sync.Mutex
	// open gives a tenant's records. The server opens them through the
	// platform, so record hooks run on what the sync writes.
	open func(ctx context.Context, tenantID string) (*records.Service, error)
}

func New(config Config, manager *tenant.Manager) (*Syncer, error) {
	if (config.ClientID == "") != (config.ClientSecret == "") {
		return nil, errors.New("google sync needs both a client id and a client secret")
	}
	state, err := openState(config.DataDir)
	if err != nil {
		return nil, err
	}
	config.PublicURL = strings.TrimSuffix(config.PublicURL, "/")
	config.Relay = strings.TrimSuffix(config.Relay, "/")
	if relay, err := url.Parse(config.Relay); config.Relay != "" && (err != nil || relay.Host == "" || (relay.Scheme != "https" && relay.Hostname() != "localhost" && relay.Hostname() != "127.0.0.1")) {
		return nil, errors.New("the sign-in relay must be an https address")
	}
	return &Syncer{
		config:  config,
		urls:    googleEndpoints(config.Endpoint),
		manager: manager,
		state:   state,
		client:  &http.Client{Timeout: 15 * time.Second},
		open: func(ctx context.Context, id string) (*records.Service, error) {
			service, _, err := manager.Service(ctx, id)
			return service, err
		},
	}, nil
}

func (s *Syncer) Close() error { return s.state.db.Close() }

// googleApp is the OAuth client that asks Google for a mailbox: a client ID
// and secret held here, or a relay that holds them and signs in for us.
type googleApp struct{ id, secret, relay string }

// ErrNoKeys means nobody has given this tenant a Google app yet.
var ErrNoKeys = errors.New("google sync is not set up: add your Google app's keys on the Gmail screen")

// ErrBadKeys covers keys that cannot be saved.
var ErrBadKeys = errors.New("google app keys not saved")

// app is the Google app a tenant signs in through: the server's own when
// it has one, else the keys the tenant saved, else the relay.
func (s *Syncer) app(ctx context.Context, tenantID string) (googleApp, error) {
	if s.config.ClientID != "" {
		return googleApp{id: s.config.ClientID, secret: s.config.ClientSecret}, nil
	}
	app, found, err := s.state.app(ctx, tenantID)
	switch {
	case err != nil || found:
		return app, err
	case s.config.Relay != "":
		return googleApp{relay: s.config.Relay}, nil
	}
	return googleApp{}, ErrNoKeys
}

// The routes a mailbox can sign in by. It is renewed by the one it came by:
// Google honours a sign-in only for the app that asked for it.
const (
	routeRelay = "relay"
	routeKeys  = "keys"
)

// routeGone is why a mailbox can no longer be renewed, in words for its owner.
type routeGone string

func (r routeGone) Error() string { return string(r) }

// appOf is the Google app that renews a mailbox: the one it signed in through.
func (s *Syncer) appOf(ctx context.Context, c *Connection) (googleApp, error) {
	switch c.route {
	case routeRelay:
		if s.config.Relay == "" {
			return googleApp{}, routeGone("This mailbox was connected through the shared sign-in, which this CRM no longer uses. Connect it again.")
		}
		return googleApp{relay: s.config.Relay}, nil
	case routeKeys:
		if s.config.ClientID != "" {
			return googleApp{id: s.config.ClientID, secret: s.config.ClientSecret}, nil
		}
		app, found, err := s.state.app(ctx, c.Tenant)
		if err == nil && !found {
			err = routeGone("This mailbox was connected with your own Google app, and its keys have been removed. Connect it again.")
		}
		return app, err
	}
	// Connected before routes were kept: whatever sign-in the tenant has now.
	app, err := s.app(ctx, c.Tenant)
	if errors.Is(err, ErrNoKeys) {
		err = routeGone("The Google app this mailbox was connected with is no longer set up. Connect it again.")
	}
	return app, err
}

// Keys says where a tenant's Google app comes from, "file", "screen",
// "relay" or "" for none, and its client ID. The secret is never given back.
func (s *Syncer) Keys(ctx context.Context, tenantID string) (from, clientID string, err error) {
	app, err := s.app(ctx, tenantID)
	switch {
	case errors.Is(err, ErrNoKeys):
		return "", "", nil
	case err != nil:
		return "", "", err
	case s.config.ClientID != "":
		return "file", app.id, nil
	case app.relay != "":
		return "relay", "", nil
	}
	return "screen", app.id, nil
}

// RelayHost names the sign-in relay this server may use, or "".
func (s *Syncer) RelayHost() string {
	relay, err := url.Parse(s.config.Relay)
	if err != nil {
		return ""
	}
	return relay.Host
}

// ForgetKeys drops the keys a tenant typed in, so sign-in goes back to the
// relay if there is one. Mailboxes connected through them must be connected again.
func (s *Syncer) ForgetKeys(ctx context.Context, tenantID string) error {
	return s.state.forgetApp(ctx, tenantID)
}

// SetKeys saves the Google app keys a tenant typed in. Mailboxes connected
// through other keys must be connected again.
func (s *Syncer) SetKeys(ctx context.Context, tenantID, clientID, clientSecret string) error {
	app := googleApp{id: strings.TrimSpace(clientID), secret: strings.TrimSpace(clientSecret)}
	switch {
	case s.config.ClientID != "":
		return fmt.Errorf("%w: this server takes them from its .env file", ErrBadKeys)
	case app.id == "" || app.secret == "":
		return fmt.Errorf("%w: give both the client ID and the client secret", ErrBadKeys)
	case strings.ContainsAny(app.id+app.secret, " \t\r\n"):
		return fmt.Errorf("%w: a key has a space in it; copy each one again", ErrBadKeys)
	}
	return s.state.saveApp(ctx, tenantID, app)
}

// CallbackPath is the redirect URI to register on the Google OAuth client.
const CallbackPath = "/public/google/callback"

func (s *Syncer) redirectURI() string { return s.config.PublicURL + CallbackPath }

// lock serializes work on one mailbox, so a disconnect waits for a running
// sync and two syncs never overlap.
func (s *Syncer) lock(tenantID, email string) func() {
	value, _ := s.locks.LoadOrStore(tenantID+"/"+email, &sync.Mutex{})
	mutex := value.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

// ConnectURL is the Google consent page that connects a mailbox to a tenant.
func (s *Syncer) ConnectURL(ctx context.Context, tenantID string) (string, error) {
	app, err := s.app(ctx, tenantID)
	if err != nil {
		return "", err
	}
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	state := hex.EncodeToString(random)
	// Through a relay, the verifier proves later that this server began the
	// sign-in: the relay is shown only its hash now.
	verifier := ""
	if app.relay != "" {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return "", err
		}
		verifier = base64.RawURLEncoding.EncodeToString(secret)
	}
	if err := s.state.putState(ctx, state, tenantID, verifier, time.Now().Add(10*time.Minute)); err != nil {
		return "", err
	}
	if app.relay != "" {
		challenge := sha256.Sum256([]byte(verifier))
		return app.relay + "/start?" + url.Values{
			"return":    {s.redirectURI()},
			"state":     {state},
			"challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
		}.Encode(), nil
	}
	return s.urls.auth + "?" + url.Values{
		"client_id":     {app.id},
		"redirect_uri":  {s.redirectURI()},
		"response_type": {"code"},
		"scope":         {scopeGmail},
		"access_type":   {"offline"},
		"prompt":        {"consent"},
		"state":         {state},
	}.Encode(), nil
}

// ErrBadSignIn covers a return from Google that cannot be trusted or used.
var ErrBadSignIn = errors.New("google sign-in failed")

// Finish handles Google's return: it trades the code for a grant, learns
// which account it reaches, and stores it for the tenant that asked.
func (s *Syncer) Finish(ctx context.Context, state, code string) (string, error) {
	tenantID, verifier, found, err := s.state.takeState(ctx, state)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("%w: the link expired or was already used; start again", ErrBadSignIn)
	}
	if code == "" {
		return "", fmt.Errorf("%w: access was not granted", ErrBadSignIn)
	}
	app, err := s.app(ctx, tenantID)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignIn, err)
	}
	route := routeKeys
	if app.relay != "" {
		route = routeRelay
	}
	grant, err := s.requestToken(ctx, app, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.redirectURI()}, "verifier": {verifier},
	})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignIn, err)
	}
	if grant.refresh == "" {
		return "", fmt.Errorf("%w: google sent no offline access", ErrBadSignIn)
	}
	// A person may untick the mail permission on Google's screen.
	if !slices.Contains(strings.Fields(grant.scope), scopeGmail) {
		return "", fmt.Errorf("%w: Gmail access was not granted", ErrBadSignIn)
	}
	var profile struct {
		EmailAddress string `json:"emailAddress"`
	}
	if err := s.get(ctx, grant.access, s.urls.gmail+"/profile", nil, &profile); err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignIn, err)
	}
	email := strings.ToLower(profile.EmailAddress)
	if email == "" {
		return "", fmt.Errorf("%w: google did not say which mailbox this is", ErrBadSignIn)
	}
	defer s.lock(tenantID, email)()
	return email, s.state.saveConnection(ctx, tenantID, email, route, grant)
}

// Connections lists a tenant's mailboxes and how their sync is going.
func (s *Syncer) Connections(ctx context.Context, tenantID string) ([]Connection, error) {
	connections, err := s.state.connections(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for i := range connections {
		var gone routeGone
		if _, err := s.appOf(ctx, &connections[i]); errors.As(err, &gone) {
			connections[i].Reconnect = string(gone)
		} else if err != nil {
			return nil, err
		}
	}
	return connections, nil
}

// Settings are the per-mailbox choices; nil leaves one as it is.
type Settings struct {
	AutoAddEmail  *bool     `json:"auto_add_email,omitempty"`
	StoreBody     *bool     `json:"store_body,omitempty"`
	KeepUnmatched *bool     `json:"keep_unmatched,omitempty"`
	SkipDomains   *[]string `json:"skip_domains,omitempty"`
}

func (s *Syncer) Configure(ctx context.Context, tenantID, email string, settings Settings) (Connection, error) {
	email = strings.ToLower(email)
	defer s.lock(tenantID, email)()
	connection, err := s.state.connection(ctx, tenantID, email)
	if err != nil {
		return Connection{}, err
	}
	if settings.AutoAddEmail != nil {
		connection.AutoAddEmail = *settings.AutoAddEmail
	}
	if settings.StoreBody != nil {
		connection.StoreBody = *settings.StoreBody
	}
	if settings.KeepUnmatched != nil {
		connection.KeepUnmatched = *settings.KeepUnmatched
	}
	if settings.SkipDomains != nil {
		connection.SkipDomains = strings.Fields(strings.ToLower(strings.Join(*settings.SkipDomains, " ")))
	}
	return connection, s.state.saveSettings(ctx, connection)
}

// Disconnect forgets the mailbox and its secrets. Copied records stay.
func (s *Syncer) Disconnect(ctx context.Context, tenantID, email string) error {
	email = strings.ToLower(email)
	defer s.lock(tenantID, email)()
	connection, err := s.state.connection(ctx, tenantID, email)
	if err != nil {
		return err
	}
	// Revoking ends the grant for every tenant, so only the last one does it.
	elsewhere, err := s.state.connectedElsewhere(ctx, tenantID, email)
	if err != nil {
		return err
	}
	if !elsewhere {
		response, err := s.client.PostForm(s.urls.revoke, url.Values{"token": {connection.refreshToken}})
		if err == nil {
			response.Body.Close()
		}
		// A failed revoke still forgets the token here.
	}
	return s.state.delete(ctx, tenantID, email)
}
