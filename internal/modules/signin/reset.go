package signin

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/rstore"
)

// Reset gives an account a new temporary password and signs it out everywhere.
// It is for whoever runs the server, and needs no email: see forgot.go for that.
// It also returns how many keys the account has, which keep working.
func Reset(ctx context.Context, dataDir, email string) (password string, keys int, err error) {
	store, err := openData(dataDir)
	if err != nil {
		return "", 0, err
	}
	defer store.Close()
	email = strings.ToLower(strings.TrimSpace(email))
	password = randomToken()[:16]
	hash, err := hashPassword(password)
	if err != nil {
		return "", 0, err
	}
	err = store.Update(ctx, func(tx *sql.Tx) error {
		u, found, err := findUser(ctx, tx, "email", email)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("no account for %s", email)
		}
		if err := setPassword(ctx, tx, u.ID, hash); err != nil {
			return err
		}
		if err := unlock(ctx, tx, email); err != nil {
			return err
		}
		// The table is missing only on data written before keys existed.
		if _, err := tx.ExecContext(ctx, keySchema); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM m_signin_keys WHERE user_id = ?`, u.ID).Scan(&keys)
	})
	return password, keys, err
}

// openData opens the accounts of an existing data directory.
func openData(dataDir string) (*rstore.Store, error) {
	path := filepath.Join(dataDir, "_platform.db")
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("no CRM data in %s: %w", dataDir, err)
	}
	return rstore.Open(path)
}

// Keygen makes a key for an account, for whoever runs the server. It also
// returns the account's organisation.
func Keygen(ctx context.Context, dataDir, email, name string) (key, organisation string, err error) {
	store, err := openData(dataDir)
	if err != nil {
		return "", "", err
	}
	defer store.Close()
	email = strings.ToLower(strings.TrimSpace(email))
	err = store.Update(ctx, func(tx *sql.Tx) error {
		u, found, err := findUser(ctx, tx, "email", email)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("no account for %s", email)
		}
		if _, err := tx.ExecContext(ctx, keySchema); err != nil {
			return err
		}
		organisation = u.TenantID
		key, _, err = addKey(ctx, tx, u.ID, name)
		return err
	})
	return key, organisation, err
}

// unlock forgets the wrong passwords counted for an address, from anywhere.
func unlock(ctx context.Context, tx *sql.Tx, email string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM m_signin_lockouts WHERE email = ?1
		OR substr(email, 1, length(?1) + 1) = ?1 || '|'`, email)
	return err
}

// setPassword stores a new hash, ends every sign-in made with the old one, and
// cancels every reset code still open.
func setPassword(ctx context.Context, tx *sql.Tx, userID, hash string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE m_signin_users SET password_hash = ? WHERE id = ?`, hash, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM m_signin_sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	// The table is missing only on data written before reset codes existed.
	if _, err := tx.ExecContext(ctx, resetSchema); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM m_signin_resets WHERE user_id = ?`, userID)
	return err
}

// changePassword needs the current password and returns a fresh sign-in.
func (s *service) changePassword(r *platform.Request) (any, error) {
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	u, err := s.checkPassword(r, r.Principal.Name, in.Current)
	if err == errBadCredentials {
		// Not a 401: the caller is signed in, only the password typed is wrong.
		return nil, platform.BadRequest("the current password is wrong")
	}
	if err != nil {
		return nil, err
	}
	hash, err := hashPassword(in.New)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	var body map[string]any
	err = s.update(ctx, func(tx *sql.Tx) error {
		if err := setPassword(ctx, tx, u.ID, hash); err != nil {
			return err
		}
		body, err = open(ctx, tx, u, session{})
		return err
	})
	if err == nil {
		signedOut(u.Email, "the password was changed, which ends every sign-in made with the old one")
	}
	return body, err
}
