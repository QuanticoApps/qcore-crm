package signin

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// idleSchema holds the sign-out time an account chose. No row means the default.
const idleSchema = `CREATE TABLE IF NOT EXISTS m_signin_idle (
	user_id TEXT PRIMARY KEY, minutes INTEGER NOT NULL)`

type idleChoice struct {
	Minutes int    `json:"minutes"`
	Label   string `json:"label"`
}

// idleChoices are the sign-out times an account may choose. The first is the default.
var idleChoices = []idleChoice{
	{int(idleTTL / time.Minute), "30 minutes"}, {120, "2 hours"}, {480, "8 hours"},
	{1440, "1 day"}, {10080, "1 week"}, {43200, "30 days"},
}

func idleLabel(d time.Duration) string {
	for _, c := range idleChoices {
		if time.Duration(c.Minutes)*time.Minute == d {
			return c.Label
		}
	}
	return d.String()
}

// limits are how long a sign-in may sit unused, and how long it may last at all.
type limits struct{ idle, absolute time.Duration }

// newLimits lets a sign-in last a day, or as long as it may sit unused when
// that is longer, so a longer sign-out time is never cut short.
func newLimits(minutes int) limits {
	l := limits{idle: time.Duration(minutes) * time.Minute, absolute: absoluteTTL}
	if l.idle > l.absolute {
		l.absolute = l.idle
	}
	return l
}

func limitsFor(ctx context.Context, tx *sql.Tx, userID string) (limits, error) {
	minutes := idleChoices[0].Minutes
	err := tx.QueryRowContext(ctx, `SELECT minutes FROM m_signin_idle WHERE user_id = ?`, userID).Scan(&minutes)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return newLimits(minutes), err
}

// ended says in plain words why a session is over, or "" while it is not.
func (s session) ended(l limits) string {
	now := clock()
	switch {
	case now.Sub(time.Unix(s.LastActivity, 0)) > l.idle:
		return "You were signed out after " + idleLabel(l.idle) + " without use."
	case now.Sub(time.Unix(s.StartedAt, 0)) > l.absolute:
		return "You were signed out because you last signed in more than " + idleLabel(l.absolute) + " ago."
	}
	return ""
}

func (s *service) signoutTime(r *platform.Request) (any, error) {
	ctx := r.Context()
	var l limits
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		l, err = limitsFor(ctx, tx, r.Principal.ID)
		return err
	})
	return map[string]any{"minutes": int(l.idle / time.Minute), "choices": idleChoices}, err
}

// setSignoutTime saves the choice and applies it to every sign-in the account has now.
func (s *service) setSignoutTime(r *platform.Request) (any, error) {
	var in struct {
		Minutes int `json:"minutes"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	allowed := false
	for _, c := range idleChoices {
		allowed = allowed || c.Minutes == in.Minutes
	}
	if !allowed {
		return nil, platform.BadRequest("choose one of the sign-out times offered")
	}
	ctx := r.Context()
	lasts := int64(newLimits(in.Minutes).absolute / time.Second)
	err := s.update(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO m_signin_idle (user_id, minutes) VALUES (?, ?)
			ON CONFLICT (user_id) DO UPDATE SET minutes = excluded.minutes`, r.Principal.ID, in.Minutes); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE m_signin_sessions SET access_expires = started_at + ?,
			refresh_expires = MAX(refresh_expires, started_at + ?) WHERE user_id = ? AND used = 0`, lasts, lasts, r.Principal.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.signoutTime(r)
}
