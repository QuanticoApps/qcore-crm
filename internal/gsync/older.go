package gsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Older email is brought in on request, a page a minute. Google allows a
// mailbox 6,000 quota units a minute: listing costs 5, reading a message's
// headers 20 and its full text 60. A page of 120 header reads leaves room
// for the full text of the few that match and for the forward sync.
//
// A mailbox that also keeps email matching nobody has the full text read of
// nearly every message, so its page is smaller.
const (
	olderPage    = 120
	olderPageAll = 50
)

const (
	olderRunning = "running"
	olderDone    = "done"
	olderStopped = "stopped"
)

// Older is one mailbox's request for mail from before it was connected.
type Older struct {
	Since   *time.Time `json:"since,omitempty"` // absent: all of it
	Seen    int        `json:"seen"`            // emails looked at so far
	Filed   int        `json:"filed"`           // of those, filed on someone
	State   string     `json:"state"`           // running, done or stopped
	Error   string     `json:"error,omitempty"` // why it is waiting; it retries by itself
	EndedAt *time.Time `json:"ended_at,omitempty"`

	page string
}

// ErrBadOlder covers a request for older email that cannot be met.
var ErrBadOlder = errors.New("older email not started")

// BringOlder starts copying a mailbox's mail of the last days, or all of it
// when days is 0. It replaces an earlier request. Running it again is safe:
// an email already filed is passed over.
func (s *Syncer) BringOlder(ctx context.Context, tenantID, email string, days int) (Connection, error) {
	if days < 0 || days > 36500 {
		return Connection{}, fmt.Errorf("%w: choose how far back to go", ErrBadOlder)
	}
	email = strings.ToLower(email)
	defer s.lock(tenantID, email)()
	if _, err := s.state.connection(ctx, tenantID, email); err != nil {
		return Connection{}, err
	}
	since := int64(0)
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days).Unix()
	}
	if err := s.state.startOlder(ctx, tenantID, email, since); err != nil {
		return Connection{}, err
	}
	return s.state.connection(ctx, tenantID, email)
}

// StopOlder ends a running request. What it filed stays.
func (s *Syncer) StopOlder(ctx context.Context, tenantID, email string) (Connection, error) {
	email = strings.ToLower(email)
	defer s.lock(tenantID, email)()
	connection, err := s.state.connection(ctx, tenantID, email)
	if err != nil {
		return Connection{}, err
	}
	if connection.Older == nil || connection.Older.State != olderRunning {
		return connection, nil
	}
	run := *connection.Older
	run.State, run.Error = olderStopped, ""
	if err := s.state.saveOlder(ctx, tenantID, email, run, time.Time{}); err != nil {
		return Connection{}, err
	}
	return s.state.connection(ctx, tenantID, email)
}

// olderStep reads one page of a mailbox's older mail, newest page first,
// and files what matches someone already in the CRM, or all of it when the
// mailbox keeps email that matches nobody. It never adds people.
// A page that fails is read again; nothing is filed twice.
func (s *Syncer) olderStep(ctx context.Context, tenantID, email string) error {
	defer s.lock(tenantID, email)()
	connections, err := s.state.connections(ctx, tenantID)
	if err != nil {
		return err
	}
	current := job{ours: identityOf(connections)}
	found := false
	for _, connection := range connections {
		if connection.Email == email {
			current.connection, found = connection, true
		}
	}
	if !found || current.connection.NeedsReconnect || current.connection.Older == nil || current.connection.Older.State != olderRunning {
		return nil
	}
	run := *current.connection.Older

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	stepErr := func() error {
		if current.records, err = s.open(ctx, tenantID); err != nil {
			return fmt.Errorf("open tenant: %w", err)
		}
		if err := ensureIndexes(ctx, current.records); err != nil {
			return err
		}
		if current.accessToken, err = s.accessToken(ctx, &current.connection); err != nil {
			return err
		}
		size := olderPage
		if current.connection.KeepUnmatched {
			size = olderPageAll
		}
		query := url.Values{"maxResults": {strconv.Itoa(size)}}
		if run.Since != nil {
			query.Set("q", "after:"+strconv.FormatInt(run.Since.Unix(), 10))
		}
		if run.page != "" {
			query.Set("pageToken", run.page)
		}
		var list struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := s.get(ctx, current.accessToken, s.urls.gmail+"/messages", query, &list); err != nil {
			return err
		}
		seen, filed := 0, 0
		// Oldest first within the page, so a reply finds its conversation.
		for i := len(list.Messages) - 1; i >= 0; i-- {
			stored, err := s.olderMessage(ctx, &current, list.Messages[i].ID)
			if err != nil {
				return err
			}
			seen++
			if stored {
				filed++
			}
		}
		run.Seen, run.Filed, run.page = run.Seen+seen, run.Filed+filed, list.NextPageToken
		if list.NextPageToken == "" {
			run.State = olderDone
		}
		return nil
	}()

	// Settle even when the request that asked for the step has gone away.
	settle := context.WithoutCancel(ctx)
	next := time.Now().Add(time.Minute)
	run.Error = ""
	var limited rateLimited
	switch {
	case errors.Is(stepErr, errReconnect):
		if err := s.state.markReconnect(settle, tenantID, email); err != nil {
			return err
		}
		run.Error = stepErr.Error()
	case errors.As(stepErr, &limited):
		next = time.Now().Add(limited.retryAfter)
		run.Error = stepErr.Error()
	case stepErr != nil:
		run.Error = stepErr.Error()
		log.Printf("google sync: tenant %s older email step failed", tenantID)
	}
	return s.state.saveOlder(settle, tenantID, email, run, next)
}

// olderMessage files one older message if it belongs to someone or is kept unfiled. It reads
// the headers first and the text only when the message will be kept.
func (s *Syncer) olderMessage(ctx context.Context, job *job, id string) (bool, error) {
	target := s.urls.gmail + "/messages/" + url.PathEscape(id)
	var raw gmailMessage
	err := s.get(ctx, job.accessToken, target, url.Values{"format": {"metadata"}}, &raw)
	if errors.Is(err, errCursorGone) {
		return false, nil // deleted since it was listed
	}
	if err != nil {
		return false, err
	}
	headers, ok := parseGmail(raw)
	if !ok {
		return false, nil
	}
	found, wanted, err := s.filing(ctx, job, headers, false)
	if err != nil || !wanted {
		return false, err
	}
	err = s.get(ctx, job.accessToken, target, url.Values{"format": {"full"}}, &raw)
	if errors.Is(err, errCursorGone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	full, ok := parseGmail(raw)
	if !ok {
		return false, nil
	}
	if err := s.write(ctx, job, full, found); err != nil {
		if err = s.write(ctx, job, full, found); err != nil {
			// The error can quote what the item holds, so it is not logged.
			log.Printf("google sync: tenant %s could not store older item %s", job.connection.Tenant, id)
			return false, nil
		}
	}
	return true, nil
}

func (s *stateStore) startOlder(ctx context.Context, tenant, email string, since int64) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO older (tenant, email, since) VALUES (?, ?, ?)
ON CONFLICT (tenant, email) DO UPDATE SET since = excluded.since, page = '', seen = 0, filed = 0,
  state = 'running', error = '', next_at = 0, ended_at = 0`, tenant, email, since)
	return err
}

func (s *stateStore) older(ctx context.Context, tenant, email string) (*Older, error) {
	var run Older
	var since, ended int64
	err := s.db.QueryRowContext(ctx,
		`SELECT since, page, seen, filed, state, error, ended_at FROM older WHERE tenant = ? AND email = ?`,
		tenant, email).Scan(&since, &run.page, &run.Seen, &run.Filed, &run.State, &run.Error, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if since > 0 {
		at := time.Unix(since, 0).UTC()
		run.Since = &at
	}
	if ended > 0 {
		at := time.Unix(ended, 0).UTC()
		run.EndedAt = &at
	}
	return &run, nil
}

// saveOlder records a step; a request that is no longer running gets its
// end time.
func (s *stateStore) saveOlder(ctx context.Context, tenant, email string, run Older, next time.Time) error {
	ended := int64(0)
	if run.State != olderRunning {
		ended = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE older SET page = ?, seen = ?, filed = ?, state = ?, error = ?, next_at = ?, ended_at = ?
WHERE tenant = ? AND email = ?`,
		run.page, run.Seen, run.Filed, run.State, run.Error, next.Unix(), ended, tenant, email)
	return err
}

// dueOlder lists the mailboxes whose older mail has a page to read now.
func (s *stateStore) dueOlder(ctx context.Context, tenant string, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT o.email FROM older o JOIN connections c ON c.tenant = o.tenant AND c.email = o.email
WHERE o.tenant = ? AND o.state = 'running' AND c.needs_reconnect = 0 AND o.next_at <= ? ORDER BY o.email`,
		tenant, now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		out = append(out, email)
	}
	return out, rows.Err()
}
