package signin

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// A key lets a program or an AI assistant work on its owner's data. It lasts
// until removed. It cannot change the password or make other keys.
const (
	keyPrefix = "qk_"
	maxKeys   = 20
)

const keySchema = `CREATE TABLE IF NOT EXISTS m_signin_keys (
	id TEXT PRIMARY KEY, user_id TEXT NOT NULL, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE,
	hint TEXT NOT NULL, created_at INTEGER NOT NULL, last_used INTEGER NOT NULL DEFAULT 0)`

type apiKey struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Hint     string     `json:"hint"` // the last characters, to tell keys apart
	Created  time.Time  `json:"created_at"`
	LastUsed *time.Time `json:"last_used_at,omitempty"`
}

func (s *service) authenticateKey(ctx context.Context, tenantID, token string) (platform.Principal, bool, error) {
	var u user
	var id string
	var lastUsed int64
	found := false
	err := s.view(ctx, func(tx *sql.Tx) error {
		var userID string
		err := tx.QueryRowContext(ctx, `SELECT id, user_id, last_used FROM m_signin_keys WHERE hash = ?`, hashToken(token)).
			Scan(&id, &userID, &lastUsed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		u, found, err = findUser(ctx, tx, "id", userID)
		return err
	})
	if err != nil || !found || (tenantID != "" && tenantID != u.TenantID) {
		return platform.Principal{}, false, err
	}
	if clock().Sub(time.Unix(lastUsed, 0)) >= touchEvery {
		err = s.update(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE m_signin_keys SET last_used = ? WHERE id = ?`, clock().Unix(), id)
			return err
		})
	}
	return platform.Principal{ID: u.ID, Name: u.Email, Key: true}, err == nil, err
}

// bySession refuses keys on routes that only a signed-in person may use.
func bySession(handler platform.Handler) platform.Handler {
	return func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		return handler(r)
	}
}

func (s *service) listKeys(r *platform.Request) (any, error) {
	ctx := r.Context()
	out := []apiKey{}
	err := s.view(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, name, hint, created_at, last_used FROM m_signin_keys
			WHERE user_id = ? ORDER BY created_at, id`, r.Principal.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key apiKey
			var created, used int64
			if err := rows.Scan(&key.ID, &key.Name, &key.Hint, &created, &used); err != nil {
				return err
			}
			key.Created = time.Unix(created, 0).UTC()
			if used > 0 {
				at := time.Unix(used, 0).UTC()
				key.LastUsed = &at
			}
			out = append(out, key)
		}
		return rows.Err()
	})
	return map[string]any{"keys": out}, err
}

// createKey answers with the key itself. It is stored scrambled, so this is
// the only time anyone sees it.
func (s *service) createKey(r *platform.Request) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return nil, platform.BadRequest("give the key a name of 100 characters or less")
	}
	var key, id string
	ctx := r.Context()
	err := s.update(ctx, func(tx *sql.Tx) (err error) {
		key, id, err = addKey(ctx, tx, r.Principal.ID, name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return platform.Status{Code: 201, Body: map[string]any{"id": id, "name": name, "key": key}}, nil
}

// addKey stores a new key for the user, scrambled.
func addKey(ctx context.Context, tx *sql.Tx, userID, name string) (key, id string, err error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM m_signin_keys WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return "", "", err
	}
	if count >= maxKeys {
		return "", "", platform.Conflict("you have %d keys; remove one first", count)
	}
	key, id = keyPrefix+randomToken(), newID("key")
	_, err = tx.ExecContext(ctx, `INSERT INTO m_signin_keys (id, user_id, name, hash, hint, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, userID, name, hashToken(key), key[len(key)-4:], clock().Unix())
	return key, id, err
}

func (s *service) deleteKey(r *platform.Request) (any, error) {
	ctx := r.Context()
	err := s.update(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM m_signin_keys WHERE id = ? AND user_id = ?`, r.PathValue("id"), r.Principal.ID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count == 0 {
			return errors.Join(err, platform.NotFound("no such key"))
		}
		return nil
	})
	return map[string]bool{"deleted": true}, err
}
