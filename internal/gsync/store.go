// Package gsync copies Gmail into a tenant, read-only.
//
// The sync rules are ported from open-crm (https://github.com/every-app/open-crm),
// MIT License, Copyright (c) 2026 Every App, Inc.
package gsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// stateFile holds Google tokens and sync bookmarks, apart from every tenant
// database so nothing that reads records can reach them. Tenant databases
// are <id>.db and ids have no dots, so no tenant can collide with it.
const stateFile = "google.sync"

var ErrNotConnected = errors.New("google mailbox not connected")

// Connection is one Google account connected to one tenant.
type Connection struct {
	Tenant         string   `json:"-"`
	Email          string   `json:"email"`
	NeedsReconnect bool     `json:"needs_reconnect"`
	AutoAddEmail   bool     `json:"auto_add_email"`
	StoreBody      bool     `json:"store_body"`
	KeepUnmatched  bool     `json:"keep_unmatched"` // also bring in email that matches nobody
	SkipDomains    []string `json:"skip_domains"`
	Sources        []Source `json:"sources"`
	Older          *Older   `json:"older,omitempty"` // the last request for older email

	// Reconnect says, in plain words, why this mailbox must be connected
	// again when the way it signed in is no longer there.
	Reconnect string `json:"reconnect,omitempty"`

	refreshToken string
	accessToken  string
	expiresAt    time.Time
	route        string // how it signed in: routeRelay, routeKeys, or "" from before routes were kept
}

// Source is the sync state of one of a connection's feeds.
type Source struct {
	Name         string     `json:"source"` // "gmail"
	LastSyncedAt *time.Time `json:"last_synced_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	Gap          *Gap       `json:"gap,omitempty"` // the last long stop that was filled

	cursor     string
	caughtUpAt time.Time // everything up to here has been read
}

// Gap is a stop so long that Google had forgotten where the sync had got to.
type Gap struct {
	Since time.Time `json:"since"` // the last complete check before it
	Found int       `json:"found"` // emails that arrived from then on
	Left  int       `json:"left"`  // of those, still to be read
}

type stateStore struct{ db *sql.DB }

func openState(dataDir string) (*stateStore, error) {
	path := filepath.Join(dataDir, stateFile)
	// Created first so it is owner-only; SQLite's WAL files copy the mode.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create google state file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS connections (
  tenant TEXT NOT NULL, email TEXT NOT NULL,
  refresh_token TEXT NOT NULL, access_token TEXT NOT NULL, expires_at INTEGER NOT NULL,
  needs_reconnect INTEGER NOT NULL DEFAULT 0,
  auto_add_email INTEGER NOT NULL DEFAULT 0,
  store_body INTEGER NOT NULL DEFAULT 0,
  skip_domains TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant, email)
);
CREATE TABLE IF NOT EXISTS sources (
  tenant TEXT NOT NULL, email TEXT NOT NULL, source TEXT NOT NULL,
  cursor TEXT NOT NULL DEFAULT '', next_sync_at INTEGER NOT NULL DEFAULT 0,
  last_synced_at INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant, email, source)
);
CREATE TABLE IF NOT EXISTS skipped (
  tenant TEXT NOT NULL, email TEXT NOT NULL, name TEXT NOT NULL, what TEXT NOT NULL,
  reason TEXT NOT NULL, seen_at INTEGER NOT NULL, PRIMARY KEY (tenant, email)
);
CREATE TABLE IF NOT EXISTS dismissed (tenant TEXT NOT NULL, email TEXT NOT NULL, PRIMARY KEY (tenant, email));
CREATE TABLE IF NOT EXISTS older (
  tenant TEXT NOT NULL, email TEXT NOT NULL, since INTEGER NOT NULL,
  page TEXT NOT NULL DEFAULT '', seen INTEGER NOT NULL DEFAULT 0, filed INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'running', error TEXT NOT NULL DEFAULT '',
  next_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant, email)
);
CREATE TABLE IF NOT EXISTS missed (
  tenant TEXT NOT NULL, email TEXT NOT NULL, seq INTEGER NOT NULL, id TEXT NOT NULL,
  PRIMARY KEY (tenant, email, seq)
);
CREATE TABLE IF NOT EXISTS gaps (
  tenant TEXT NOT NULL, email TEXT NOT NULL, since INTEGER NOT NULL, found INTEGER NOT NULL,
  PRIMARY KEY (tenant, email)
);
CREATE TABLE IF NOT EXISTS apps (tenant TEXT PRIMARY KEY, client_id TEXT NOT NULL, client_secret TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS oauth_states (state TEXT PRIMARY KEY, tenant TEXT NOT NULL, expires_at INTEGER NOT NULL);
`)
	if err == nil {
		// Files made before sign-in could go through a relay lack the first two
		// columns; files made before missed email was looked for lack the third, and
		// files made before email that matches nobody could be kept lack the fourth.
		for _, column := range []string{
			`ALTER TABLE oauth_states ADD COLUMN verifier TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE connections ADD COLUMN route TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE sources ADD COLUMN caught_up_at INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE connections ADD COLUMN keep_unmatched INTEGER NOT NULL DEFAULT 0`,
			`UPDATE sources SET caught_up_at = last_synced_at WHERE caught_up_at = 0`,
		} {
			if _, err = db.Exec(column); err != nil && strings.Contains(err.Error(), "duplicate column") {
				err = nil
			}
			if err != nil {
				break
			}
		}
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &stateStore{db: db}, nil
}

// saveApp keeps the Google app keys a tenant typed in, beside the tokens.
func (s *stateStore) saveApp(ctx context.Context, tenant string, app googleApp) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO apps (tenant, client_id, client_secret) VALUES (?, ?, ?)
ON CONFLICT (tenant) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret`,
		tenant, app.id, app.secret)
	return err
}

func (s *stateStore) app(ctx context.Context, tenant string) (googleApp, bool, error) {
	var app googleApp
	err := s.db.QueryRowContext(ctx, `SELECT client_id, client_secret FROM apps WHERE tenant = ?`, tenant).Scan(&app.id, &app.secret)
	if errors.Is(err, sql.ErrNoRows) {
		return googleApp{}, false, nil
	}
	return app, err == nil, err
}

func (s *stateStore) forgetApp(ctx context.Context, tenant string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM apps WHERE tenant = ?`, tenant)
	return err
}

// putState remembers a sign-in that has begun, with the verifier a relay
// will ask for, if it goes through one.
func (s *stateStore) putState(ctx context.Context, state, tenant, verifier string, expires time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM oauth_states WHERE expires_at < ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_states (state, tenant, expires_at, verifier) VALUES (?, ?, ?, ?)`,
		state, tenant, expires.Unix(), verifier)
	return err
}

// takeState consumes a sign-in state: it works once, before it expires.
func (s *stateStore) takeState(ctx context.Context, state string) (tenant, verifier string, found bool, err error) {
	err = s.db.QueryRowContext(ctx,
		`DELETE FROM oauth_states WHERE state = ? AND expires_at >= ? RETURNING tenant, verifier`,
		state, time.Now().Unix()).Scan(&tenant, &verifier)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return tenant, verifier, err == nil, err
}

// saveConnection stores a fresh grant and the route it came by. Reconnecting
// keeps the settings and bookmarks.
func (s *stateStore) saveConnection(ctx context.Context, tenant, email, route string, token token) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO connections (tenant, email, refresh_token, access_token, expires_at, route) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (tenant, email) DO UPDATE SET refresh_token = excluded.refresh_token,
  access_token = excluded.access_token, expires_at = excluded.expires_at, route = excluded.route, needs_reconnect = 0`,
		tenant, email, token.refresh, token.access, token.expiresAt.Unix(), route); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO sources (tenant, email, source) VALUES (?, ?, ?)
ON CONFLICT (tenant, email, source) DO UPDATE SET next_sync_at = 0, last_error = ''`,
		tenant, email, sourceGmail); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *stateStore) connections(ctx context.Context, tenant string) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT email, refresh_token, access_token, expires_at, needs_reconnect,
       auto_add_email, store_body, skip_domains, route, keep_unmatched
FROM connections WHERE tenant = ? ORDER BY email`, tenant)
	if err != nil {
		return nil, err
	}
	out := []Connection{}
	for rows.Next() {
		connection := Connection{Tenant: tenant}
		var expires int64
		var skip string
		if err := rows.Scan(&connection.Email, &connection.refreshToken, &connection.accessToken, &expires,
			&connection.NeedsReconnect, &connection.AutoAddEmail,
			&connection.StoreBody, &skip, &connection.route, &connection.KeepUnmatched); err != nil {
			rows.Close()
			return nil, err
		}
		connection.expiresAt = time.Unix(expires, 0)
		connection.SkipDomains = strings.Fields(skip)
		out = append(out, connection)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Sources, err = s.sources(ctx, tenant, out[i].Email); err != nil {
			return nil, err
		}
		if out[i].Older, err = s.older(ctx, tenant, out[i].Email); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *stateStore) sources(ctx context.Context, tenant, email string) ([]Source, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT source, cursor, last_synced_at, last_error, caught_up_at,
  COALESCE(g.since, 0), COALESCE(g.found, 0),
  (SELECT COUNT(*) FROM missed m WHERE m.tenant = s.tenant AND m.email = s.email)
FROM sources s LEFT JOIN gaps g ON g.tenant = s.tenant AND g.email = s.email
WHERE s.tenant = ? AND s.email = ? ORDER BY source DESC`,
		tenant, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		var source Source
		var synced, caughtUp, since int64
		var gap Gap
		if err := rows.Scan(&source.Name, &source.cursor, &synced, &source.LastError, &caughtUp, &since, &gap.Found, &gap.Left); err != nil {
			return nil, err
		}
		if caughtUp > 0 {
			source.caughtUpAt = time.Unix(caughtUp, 0)
		}
		if since > 0 {
			gap.Since = time.Unix(since, 0).UTC()
			source.Gap = &gap
		}
		if synced > 0 {
			at := time.Unix(synced, 0).UTC()
			source.LastSyncedAt = &at
		}
		out = append(out, source)
	}
	return out, rows.Err()
}

func (s *stateStore) connection(ctx context.Context, tenant, email string) (Connection, error) {
	all, err := s.connections(ctx, tenant)
	if err != nil {
		return Connection{}, err
	}
	for _, connection := range all {
		if connection.Email == email {
			return connection, nil
		}
	}
	return Connection{}, ErrNotConnected
}

func (s *stateStore) saveSettings(ctx context.Context, c Connection) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE connections SET auto_add_email = ?, store_body = ?, skip_domains = ?, keep_unmatched = ?
WHERE tenant = ? AND email = ?`,
		c.AutoAddEmail, c.StoreBody, strings.Join(c.SkipDomains, " "), c.KeepUnmatched, c.Tenant, c.Email)
	return err
}

func (s *stateStore) saveAccessToken(ctx context.Context, tenant, email, access string, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE connections SET access_token = ?, expires_at = ? WHERE tenant = ? AND email = ?`,
		access, expires.Unix(), tenant, email)
	return err
}

func (s *stateStore) markReconnect(ctx context.Context, tenant, email string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE connections SET needs_reconnect = 1 WHERE tenant = ? AND email = ?`, tenant, email)
	return err
}

// connectedElsewhere reports whether another tenant holds the same account.
func (s *stateStore) connectedElsewhere(ctx context.Context, tenant, email string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM connections WHERE email = ? AND tenant <> ?`, email, tenant).Scan(&count)
	return count > 0, err
}

func (s *stateStore) delete(ctx context.Context, tenant, email string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE tenant = ? AND email = ?`, tenant, email); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM older WHERE tenant = ? AND email = ?`, tenant, email); err != nil {
		return err
	}
	for _, table := range []string{"missed", "gaps"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE tenant = ? AND email = ?`, tenant, email); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM connections WHERE tenant = ? AND email = ?`, tenant, email)
	return err
}

// caughtUp records that everything up to at has been read.
func (s *stateStore) caughtUp(ctx context.Context, tenant, email, source string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sources SET caught_up_at = ? WHERE tenant = ? AND email = ? AND source = ?`,
		at.Unix(), tenant, email, source)
	return err
}

// settle records a check's outcome; lastSynced moves only on success.
func (s *stateStore) settle(ctx context.Context, tenant, email, source, cursor string, next time.Time, message string) error {
	synced := int64(0)
	if message == "" {
		synced = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE sources SET cursor = ?, next_sync_at = ?, last_error = ?,
  last_synced_at = CASE WHEN ? > 0 THEN ? ELSE last_synced_at END
WHERE tenant = ? AND email = ? AND source = ?`,
		cursor, next.Unix(), message, synced, synced, tenant, email, source)
	return err
}

type dueSource struct{ email, source string }

// due lists a tenant's sources to check now, longest-waiting first.
func (s *stateStore) due(ctx context.Context, tenant string, now time.Time) ([]dueSource, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT s.email, s.source FROM sources s
JOIN connections c ON c.tenant = s.tenant AND c.email = s.email
WHERE s.tenant = ? AND c.needs_reconnect = 0 AND s.next_sync_at <= ? ORDER BY s.next_sync_at`, tenant, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueSource
	for rows.Next() {
		var one dueSource
		if err := rows.Scan(&one.email, &one.source); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, rows.Err()
}
