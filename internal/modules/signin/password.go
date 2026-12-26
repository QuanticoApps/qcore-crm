package signin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/fastcrm/qcore/internal/platform"
)

var bcryptCost = 12

// Wrong passwords are counted for the address and the visitor together, so a
// stranger's guesses do not lock the owner out, and more loosely for the
// address alone, so guessing from many places still stops.
const (
	maxFailures       = 10
	maxFailuresAnyone = 100
	failureReset      = 15 * time.Minute
	lockFor           = 15 * time.Minute
)

// bcryptInput keeps bcrypt's 72 byte limit from rejecting long passphrases.
// Short passwords are used as they are, so they stay easy to check.
func bcryptInput(password string) []byte {
	if len(password) <= 72 {
		return []byte(password)
	}
	sum := sha256.Sum256([]byte(password))
	return []byte(base64.StdEncoding.EncodeToString(sum[:]))
}

func weakPassword(password string) error {
	length := utf8.RuneCountInString(password)
	switch {
	case length < 8:
		return platform.BadRequest("password must be at least 8 characters")
	case length > 128:
		return platform.BadRequest("password must be 128 characters or less")
	case isCommonPassword(password):
		return platform.BadRequest("this password is too common, please choose a different one")
	}
	return nil
}

func hashPassword(password string) (string, error) {
	if err := weakPassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword(bcryptInput(password), bcryptCost)
	return string(hash), err
}

// decoyHash makes an unknown address cost the same as a wrong password.
var decoyHash, _ = bcrypt.GenerateFromPassword([]byte("qcore-decoy-password"), 12)

var errBadCredentials = platform.Errorf(401, "invalid email or password")

// checkPassword verifies a sign-in, counting failures per address and locking
// it after too many. Unknown addresses lock the same way, so neither the
// answer nor the lock says whether an account exists.
func (s *service) checkPassword(r *platform.Request, email, password string) (user, error) {
	ctx := r.Context()
	now := clock().Unix()
	fromHere := email + "|" + r.ClientIP()
	var account user
	found := false
	var lockedUntil int64
	err := s.view(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(locked_until), 0) FROM m_signin_lockouts WHERE email IN (?, ?)`,
			email, fromHere).Scan(&lockedUntil)
		if err != nil {
			return err
		}
		account, found, err = findUser(ctx, tx, "email", email)
		return err
	})
	if err != nil {
		return user{}, err
	}
	if lockedUntil > now {
		return user{}, r.TooMany(time.Duration(lockedUntil-now)*time.Second, "too many failed attempts; try again later")
	}
	hash := decoyHash
	if found {
		hash = []byte(account.passwordHash)
	}
	if bcrypt.CompareHashAndPassword(hash, bcryptInput(password)) != nil || !found {
		err := errors.Join(s.countFailure(ctx, fromHere, maxFailures), s.countFailure(ctx, email, maxFailuresAnyone))
		if err != nil {
			return user{}, err
		}
		return user{}, errBadCredentials
	}
	return account, s.clearFailures(ctx, email, fromHere)
}

func (s *service) countFailure(ctx context.Context, email string, max int) error {
	now := clock()
	return s.update(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM m_signin_lockouts WHERE last_failure < ? AND locked_until < ?`,
			now.Add(-failureReset).Unix(), now.Unix()); err != nil {
			return err
		}
		var failures int
		err := tx.QueryRowContext(ctx, `SELECT failures FROM m_signin_lockouts WHERE email = ?`, email).Scan(&failures)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		failures++
		var locked int64
		if failures >= max {
			locked, failures = now.Add(lockFor).Unix(), 0
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO m_signin_lockouts (email, failures, last_failure, locked_until)
			VALUES (?, ?, ?, ?) ON CONFLICT(email) DO UPDATE SET
			failures = excluded.failures, last_failure = excluded.last_failure, locked_until = excluded.locked_until`,
			email, failures, now.Unix(), locked)
		return err
	})
}

func (s *service) clearFailures(ctx context.Context, email, fromHere string) error {
	return s.update(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM m_signin_lockouts WHERE email IN (?, ?)`, email, fromHere)
		return err
	})
}
