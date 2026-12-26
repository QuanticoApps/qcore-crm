package gsync

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Google keeps a mailbox's history for about a week. After a longer stop the
// saved place is gone, so what arrived since the last complete check is
// listed by date, kept here, and read oldest first before anything newer.

// clockSlack allows for this server's clock and Google's not agreeing.
const clockSlack = 10 * time.Minute

// findMissed takes a new place, lists what arrived since the last complete
// check, and starts reading it. It returns the old place when it fails before
// the list is kept, so the next check tries again.
func (s *Syncer) findMissed(ctx context.Context, job *job, old string) (string, error) {
	// The place comes first: what arrives during the listing is in one or both.
	place, err := s.gmailPlace(ctx, job)
	if err != nil {
		return old, err
	}
	var missed []string
	query := url.Values{"maxResults": {"500"}, "q": {"after:" + strconv.FormatInt(job.readUpTo.Add(-clockSlack).Unix(), 10)}}
	for {
		var list struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := s.get(ctx, job.accessToken, s.urls.gmail+"/messages", query, &list); err != nil {
			return old, err
		}
		for _, message := range list.Messages {
			missed = append(missed, message.ID)
		}
		if list.NextPageToken == "" {
			break
		}
		query.Set("pageToken", list.NextPageToken)
	}
	slices.Reverse(missed) // Gmail lists newest first
	if err := s.state.keepMissed(ctx, job.connection.Tenant, job.connection.Email, job.readUpTo, missed); err != nil {
		return old, err
	}
	_, err = s.fileMissed(ctx, job)
	job.more = true // what arrived during this check is still to be read
	return place, err
}

// fileMissed reads the next of the missed messages and says how many it read.
func (s *Syncer) fileMissed(ctx context.Context, job *job) (int, error) {
	tenant, email := job.connection.Tenant, job.connection.Email
	missed, err := s.state.missed(ctx, tenant, email, maxMessagesPerCheck+1)
	if err != nil || len(missed) == 0 {
		return 0, err
	}
	if len(missed) > maxMessagesPerCheck {
		missed, job.more = missed[:maxMessagesPerCheck], true
	}
	var files filer
	place := ""
	var readErr error
	for _, one := range missed {
		// Its own number is the place: from there on nothing is settled.
		place = strconv.FormatInt(one.seq, 10)
		if readErr = s.fileGmail(ctx, job, &files, one.id, place); readErr != nil {
			break
		}
		place = strconv.FormatInt(one.seq+1, 10)
	}
	place, heldErr := files.end(place)
	if readErr == nil {
		readErr = heldErr
	}
	// Kept even when the check ran out of time.
	if err := s.state.dropMissed(context.WithoutCancel(ctx), tenant, email, place); err != nil {
		return 0, err
	}
	return len(missed), readErr
}

type missedMessage struct {
	seq int64
	id  string
}

// keepMissed replaces a mailbox's list of missed messages, oldest first, and
// remembers the gap for the Gmail screen.
func (s *stateStore) keepMissed(ctx context.Context, tenant, email string, since time.Time, ids []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM missed WHERE tenant = ? AND email = ?`, tenant, email); err != nil {
		return err
	}
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT INTO missed (tenant, email, seq, id) VALUES (?, ?, ?, ?)`, tenant, email, i, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO gaps (tenant, email, since, found) VALUES (?, ?, ?, ?)
ON CONFLICT (tenant, email) DO UPDATE SET since = excluded.since, found = excluded.found`,
		tenant, email, since.Unix(), len(ids)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *stateStore) missed(ctx context.Context, tenant, email string, limit int) ([]missedMessage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, id FROM missed WHERE tenant = ? AND email = ? ORDER BY seq LIMIT ?`, tenant, email, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []missedMessage
	for rows.Next() {
		var one missedMessage
		if err := rows.Scan(&one.seq, &one.id); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, rows.Err()
}

// dropMissed forgets the messages before a place in the list.
func (s *stateStore) dropMissed(ctx context.Context, tenant, email, place string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM missed WHERE tenant = ? AND email = ? AND seq < CAST(? AS INTEGER)`,
		tenant, email, place)
	return err
}
