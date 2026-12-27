// Package signin is accounts and sessions: create an account, sign in, sign
// out, change or reset the password. Each account owns one organisation.
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

var clock = time.Now

// Times are unix seconds.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS m_signin_users (
		id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
		tenant_id TEXT NOT NULL, org_name TEXT NOT NULL, created_at INTEGER NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS m_signin_sessions (
		id TEXT PRIMARY KEY, family_id TEXT NOT NULL, user_id TEXT NOT NULL,
		access_hash TEXT NOT NULL UNIQUE, refresh_hash TEXT NOT NULL UNIQUE,
		used INTEGER NOT NULL DEFAULT 0,
		access_expires INTEGER NOT NULL, refresh_expires INTEGER NOT NULL,
		started_at INTEGER NOT NULL, last_activity INTEGER NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS m_signin_lockouts (
		email TEXT PRIMARY KEY, failures INTEGER NOT NULL,
		last_failure INTEGER NOT NULL, locked_until INTEGER NOT NULL DEFAULT 0)`,
}

const (
	accessPrefix  = "qs_"
	refreshPrefix = "qr_"
	refreshTTL    = 7 * 24 * time.Hour
	absoluteTTL   = 24 * time.Hour
	idleTTL       = 30 * time.Minute
	// touchEvery limits how often activity is written.
	touchEvery = 30 * time.Second
)

// authLimit is how many sign-ins, sign-ups, renewals and password changes one
// client address may ask for in a minute. A request that arrives already
// signed in is not counted: it is no guess, and counting it locked people
// out of a CRM they were signed in to.
var authLimit = 20

type service struct {
	app     *platform.App
	limiter *platform.Limiter
	codes   *platform.Limiter // reset codes asked for, by address typed
}

// Register adds the module to the app.
func Register(app *platform.App) {
	s := &service{app: app, limiter: platform.NewLimiter(time.Minute), codes: platform.NewLimiter(time.Hour)}
	app.GlobalTables(append(schema, keySchema, idleSchema, resetSchema, zoneSchema)...)
	app.Authenticate(s.authenticate)

	route := func(method, path string, access platform.Access, handler platform.Handler) {
		app.Route(method, "/v1/auth/"+path, access, func(r *platform.Request) (any, error) {
			if access == platform.Public || path == "password" {
				if ok, wait := s.limiter.Allow(r.ClientIP(), authLimit, clock()); !ok {
					return nil, r.TooMany(wait, "too many authentication attempts")
				}
			}
			return handler(r)
		})
	}
	route("POST", "register", platform.Public, s.register)
	route("POST", "login", platform.Public, s.login)
	route("POST", "refresh", platform.Public, s.refresh)
	route("GET", "forgot", platform.Public, s.canEmail)
	route("POST", "forgot", platform.Public, s.forgot)
	route("POST", "reset", platform.Public, s.useCode)
	route("POST", "logout", platform.SignedIn, s.logout)
	route("GET", "me", platform.SignedIn, s.me)
	route("POST", "password", platform.SignedIn, bySession(s.changePassword))
	route("GET", "keys", platform.SignedIn, bySession(s.listKeys))
	route("POST", "keys", platform.SignedIn, bySession(s.createKey))
	route("DELETE", "keys/{id}", platform.SignedIn, bySession(s.deleteKey))
	route("GET", "signout-time", platform.SignedIn, bySession(s.signoutTime))
	route("POST", "signout-time", platform.SignedIn, bySession(s.setSignoutTime))
	route("GET", "time-zone", platform.SignedIn, bySession(s.timeZone))
	route("POST", "time-zone", platform.SignedIn, bySession(s.setTimeZone))
}

func (s *service) view(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.app.Global().View(ctx, fn)
}

func (s *service) update(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.app.Global().Update(ctx, fn)
}

type user struct {
	ID, Email, TenantID, OrgName, passwordHash string
}

// findUser looks a user up by "id" or "email".
func findUser(ctx context.Context, tx *sql.Tx, column, value string) (user, bool, error) {
	var u user
	err := tx.QueryRowContext(ctx, "SELECT id, email, password_hash, tenant_id, org_name FROM m_signin_users WHERE "+column+" = ?", value).
		Scan(&u.ID, &u.Email, &u.passwordHash, &u.TenantID, &u.OrgName)
	if errors.Is(err, sql.ErrNoRows) {
		return user{}, false, nil
	}
	return u, err == nil, err
}

type session struct {
	ID, FamilyID, UserID                                   string
	Used                                                   bool
	AccessExpires, RefreshExpires, StartedAt, LastActivity int64
}

func findSession(ctx context.Context, tx *sql.Tx, column, token string) (session, bool, error) {
	var s session
	err := tx.QueryRowContext(ctx, `SELECT id, family_id, user_id, used, access_expires, refresh_expires, started_at, last_activity
		FROM m_signin_sessions WHERE `+column+" = ?", hashToken(token)).
		Scan(&s.ID, &s.FamilyID, &s.UserID, &s.Used, &s.AccessExpires, &s.RefreshExpires, &s.StartedAt, &s.LastActivity)
	if errors.Is(err, sql.ErrNoRows) {
		return session{}, false, nil
	}
	return s, err == nil, err
}

func randomToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf) // never fails on supported platforms
	return base64.RawURLEncoding.EncodeToString(buf)
}

func newID(prefix string) string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return prefix + "_" + hex.EncodeToString(buf)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// open starts a session, or continues a family when from has one, so the
// absolute timeout keeps counting from the original sign-in.
func open(ctx context.Context, tx *sql.Tx, u user, from session) (map[string]any, error) {
	now := clock()
	if from.FamilyID == "" {
		from.FamilyID, from.StartedAt = newID("fam"), now.Unix()
	}
	l, err := limitsFor(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	expires := time.Unix(from.StartedAt, 0).Add(l.absolute)
	// The refresh token lasts as long as the sign-in may, so a long sign-out time holds.
	refreshExpires := now.Add(refreshTTL)
	if expires.After(refreshExpires) {
		refreshExpires = expires
	}
	access, refresh := accessPrefix+randomToken(), refreshPrefix+randomToken()
	if _, err := tx.ExecContext(ctx, `DELETE FROM m_signin_sessions WHERE refresh_expires < ?`, now.Unix()); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO m_signin_sessions (id, family_id, user_id, access_hash, refresh_hash,
		access_expires, refresh_expires, started_at, last_activity) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("ses"), from.FamilyID, u.ID, hashToken(access), hashToken(refresh), expires.Unix(),
		refreshExpires.Unix(), from.StartedAt, now.Unix())
	return map[string]any{"access_token": access, "refresh_token": refresh,
		"expires_at": expires.UTC().Format(time.RFC3339), "tenant_id": u.TenantID}, err
}

// signedOut writes to the server log that a sign-in ended, and why, so "it
// signed me out" can be answered afterwards. Never a token or a password.
// who is "" when a renewal names a sign-in the server does not hold: nobody
// is signed out by that, so the line only says the renewal was refused.
func signedOut(who, why string) {
	if who == "" {
		log.Printf("signin: refused a renewal: %s", why)
		return
	}
	log.Printf("signin: signed out %s: %s", who, why)
}

func endFamily(ctx context.Context, tx *sql.Tx, familyID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM m_signin_sessions WHERE family_id = ?`, familyID)
	return err
}

// live returns the session behind an access token, or ok false.
func live(ctx context.Context, tx *sql.Tx, token string) (session, user, bool, error) {
	if !strings.HasPrefix(token, accessPrefix) {
		return session{}, user{}, false, nil
	}
	s, found, err := findSession(ctx, tx, "access_hash", token)
	if err != nil || !found {
		return s, user{}, false, err
	}
	l, err := limitsFor(ctx, tx, s.UserID)
	if err != nil || s.Used || clock().Unix() >= s.AccessExpires || s.ended(l) != "" {
		return s, user{}, false, err
	}
	u, found, err := findUser(ctx, tx, "id", s.UserID)
	return s, u, found, err
}

// authenticate accepts a session token or a key. It only works on the caller's own
// organisation; tenantID is "" on the sign-in routes.
func (s *service) authenticate(ctx context.Context, tenantID, token string) (platform.Principal, bool, error) {
	if strings.HasPrefix(token, keyPrefix) {
		return s.authenticateKey(ctx, tenantID, token)
	}
	var current session
	var u user
	ok := false
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		current, u, ok, err = live(ctx, tx, token)
		return err
	})
	if err != nil || !ok || (tenantID != "" && tenantID != u.TenantID) {
		return platform.Principal{}, false, err
	}
	if clock().Sub(time.Unix(current.LastActivity, 0)) >= touchEvery {
		err = s.update(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE m_signin_sessions SET last_activity = ? WHERE id = ?`, clock().Unix(), current.ID)
			return err
		})
	}
	return platform.Principal{ID: u.ID, Name: u.Email}, err == nil, err
}

var (
	emailPattern = regexp.MustCompile(`^[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}$`)
	slugBreaks   = regexp.MustCompile(`[^a-z0-9]+`)
)

// CleanEmail trims and lowercases an address, and reports whether it is one.
func CleanEmail(typed string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(typed))
	return email, len(email) <= 254 && emailPattern.MatchString(email)
}

// createTenant provisions a new organisation named after base. It never reuses
// one that exists.
func (s *service) createTenant(ctx context.Context, base string) (string, error) {
	slug := strings.Trim(slugBreaks.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if len(slug) > 50 {
		slug = strings.Trim(slug[:50], "-")
	}
	if slug == "" {
		slug = "org"
	}
	for n := 0; n <= 100; n++ {
		id := slug
		if n > 0 {
			id = slug + "-" + strconv.Itoa(n)
		}
		err := s.app.Provision(ctx, id)
		if errors.Is(err, tenant.ErrTenantAlreadyExists) {
			continue
		}
		return id, err
	}
	return "", platform.Conflict("unable to generate a unique organisation id")
}

// signupAllowed lets the first account be made, and others only when the
// operator has opened sign-up.
func (s *service) signupAllowed(ctx context.Context, tx *sql.Tx) error {
	if s.app.Config.OpenSignup {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM m_signin_users)`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return platform.Forbidden("this CRM already has its account; sign in instead")
	}
	return nil
}

func (s *service) register(r *platform.Request) (any, error) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		OrgName  string `json:"org_name"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	orgName := strings.TrimSpace(in.OrgName)
	switch {
	case email == "" || in.Password == "" || orgName == "":
		return nil, platform.BadRequest("email, password and org_name are required")
	case len(email) > 254 || !emailPattern.MatchString(email):
		return nil, platform.BadRequest("invalid email address")
	case len(orgName) > 100:
		return nil, platform.BadRequest("names must be 100 characters or less")
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	taken := platform.Conflict("email already registered")
	// Checked first so a refusal does not leave an empty organisation.
	err = s.view(ctx, func(tx *sql.Tx) error {
		if err := s.signupAllowed(ctx, tx); err != nil {
			return err
		}
		_, found, err := findUser(ctx, tx, "email", email)
		if err == nil && found {
			err = taken
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	tenantID, err := s.createTenant(ctx, orgName)
	if err != nil {
		return nil, err
	}
	u := user{ID: newID("usr"), Email: email, TenantID: tenantID, OrgName: orgName}
	var body map[string]any
	err = s.update(ctx, func(tx *sql.Tx) error {
		// Checked again where no second sign-up can slip in between.
		if err := s.signupAllowed(ctx, tx); err != nil {
			return err
		}
		if err := addUser(ctx, tx, u, hash); err != nil {
			return err
		}
		body, err = open(ctx, tx, u, session{})
		return err
	})
	if err != nil {
		return nil, err
	}
	return platform.Status{Code: 201, Body: body}, nil
}

func (s *service) login(r *platform.Request) (any, error) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" || in.Password == "" || len(email) > 254 || len(in.Password) > 1024 {
		return nil, platform.BadRequest("email and password are required")
	}
	u, err := s.checkPassword(r, email, in.Password)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	err = s.update(r.Context(), func(tx *sql.Tx) error {
		body, err = open(r.Context(), tx, u, session{})
		return err
	})
	return body, err
}

// refresh rotates the tokens. A refresh token works once: a second use means
// it was copied, so the whole family is ended.
func (s *service) refresh(r *platform.Request) (any, error) {
	var in struct {
		Token string `json:"refresh_token"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	invalid := platform.Errorf(401, "invalid or expired token")
	var body map[string]any
	refused := false
	var who, logged string
	err := s.update(ctx, func(tx *sql.Tx) error {
		old, found, err := findSession(ctx, tx, "refresh_hash", in.Token)
		if err != nil || !found {
			refused, logged = true, "that sign-in is not there; it ended earlier (in another tab, or by a password reset) or never existed"
			return err
		}
		u, found, err := findUser(ctx, tx, "id", old.UserID)
		if err != nil {
			return err
		}
		l, err := limitsFor(ctx, tx, old.UserID)
		if err != nil {
			return err
		}
		why := old.ended(l)
		if old.Used || why != "" || clock().Unix() >= old.RefreshExpires || !found {
			refused, who = true, u.Email
			switch {
			case old.Used:
				logged = "its renewal was used a second time, so every tab of that sign-in was ended"
			case why != "":
				invalid = platform.Errorf(401, "%s", why)
				logged = strings.TrimSuffix(strings.TrimPrefix(why, "You were signed out "), ".")
			case !found:
				logged = "the account is gone"
			default:
				logged = "the renewal ran out"
			}
			return endFamily(ctx, tx, old.FamilyID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE m_signin_sessions SET used = 1 WHERE id = ?`, old.ID); err != nil {
			return err
		}
		body, err = open(ctx, tx, u, old)
		return err
	})
	if err == nil && refused {
		signedOut(who, logged)
		err = invalid
	}
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (s *service) logout(r *platform.Request) (any, error) {
	ctx := r.Context()
	err := s.update(ctx, func(tx *sql.Tx) error {
		current, _, ok, err := live(ctx, tx, platform.BearerToken(r.Request))
		if err != nil || !ok {
			return err
		}
		return endFamily(ctx, tx, current.FamilyID)
	})
	if err == nil {
		signedOut(r.Principal.Name, "Sign out was pressed")
	}
	return map[string]any{"message": "logged out"}, err
}

func (s *service) me(r *platform.Request) (any, error) {
	ctx := r.Context()
	var u user
	var zone string
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		if u, _, err = findUser(ctx, tx, "id", r.Principal.ID); err != nil {
			return err
		}
		zone, err = zoneFor(ctx, tx, r.Principal.ID)
		return err
	})
	return map[string]any{"email": u.Email, "org_id": u.TenantID, "org_name": u.OrgName, "time_zone": zone}, err
}
