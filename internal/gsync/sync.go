package gsync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/records"
)

const (
	syncEvery    = 5 * time.Minute
	catchUpEvery = 2 * time.Minute // while there is more to read
	checkTimeout = 2 * time.Minute
)

// job is what one check of one source works with.
type job struct {
	connection  Connection
	accessToken string
	records     *records.Service
	ours        identity

	readUpTo   time.Time // when a check last had read everything
	more       bool      // set by a check that left something for the next
	caughtUpTo time.Time // set by a check that read everything up to then
}

type syncFunc func(*Syncer, context.Context, *job, string) (string, error)

var syncers = map[string]syncFunc{
	sourceGmail: (*Syncer).syncGmail,
}

// filer files a check's items one at a time. One that fails twice is logged
// by id alone and passed over once a later one is stored, so one bad message
// cannot hold its mailbox back; until then the check keeps its place.
type filer struct {
	held bool
	at   string
}

func (f *filer) file(job *job, id, cursor string, write func() error) {
	err := write()
	if err != nil {
		err = write()
	}
	if err == nil {
		f.held = false
		return
	}
	// The error can quote what the item holds, so it is not logged.
	log.Printf("google sync: tenant %s could not store item %s", job.connection.Tenant, id)
	if !f.held {
		f.held, f.at = true, cursor
	}
}

func (f *filer) place(cursor string) string {
	if f.held {
		return f.at
	}
	return cursor
}

func (f *filer) end(cursor string) (string, error) {
	if f.held {
		return f.at, errors.New("an item could not be stored; the next check retries it")
	}
	return cursor, nil
}

// SyncNow checks every mailbox of one tenant and returns how each went.
func (s *Syncer) SyncNow(ctx context.Context, tenantID string) ([]Connection, error) {
	connections, err := s.state.connections(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, connection := range connections {
		for _, source := range connection.Sources {
			if err := s.check(ctx, tenantID, connection.Email, source.Name); err != nil {
				return nil, err
			}
		}
		if err := s.olderStep(ctx, tenantID, connection.Email); err != nil {
			return nil, err
		}
	}
	return s.Connections(ctx, tenantID)
}

// check syncs one source and records the outcome on it. The error it returns
// is qcore's own; Google's failures are recorded for the user to see.
func (s *Syncer) check(ctx context.Context, tenantID, email, source string) error {
	run, known := syncers[source]
	if !known {
		return nil
	}
	defer s.lock(tenantID, email)()
	connections, err := s.state.connections(ctx, tenantID)
	if err != nil {
		return err
	}
	current := job{ours: identityOf(connections)}
	cursor := ""
	found := false
	for _, connection := range connections {
		for _, state := range connection.Sources {
			if connection.Email == email && state.Name == source {
				current.connection, cursor, found = connection, state.cursor, true
				current.readUpTo = state.caughtUpAt
			}
		}
	}
	if !found || current.connection.NeedsReconnect {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	next := time.Now().Add(syncEvery)
	syncErr := func() error {
		if current.records, err = s.open(ctx, tenantID); err != nil {
			return fmt.Errorf("open tenant: %w", err)
		}
		if err := ensureIndexes(ctx, current.records); err != nil {
			return err
		}
		if current.accessToken, err = s.accessToken(ctx, &current.connection); err != nil {
			return err
		}
		cursor, err = run(s, ctx, &current, cursor)
		return err
	}()

	// Settle even when the request that asked for the check has gone away.
	settle := context.WithoutCancel(ctx)
	message := ""
	var limited rateLimited
	var gone routeGone
	switch {
	case syncErr == nil && current.more:
		next = time.Now().Add(catchUpEvery)
	case errors.As(syncErr, &gone):
		// Not Google's doing, and it mends itself if the route comes back.
		message = syncErr.Error()
	case errors.Is(syncErr, errReconnect):
		if err := s.state.markReconnect(settle, tenantID, email); err != nil {
			return err
		}
		message = syncErr.Error()
	case errors.As(syncErr, &limited):
		next = time.Now().Add(limited.retryAfter)
		message = syncErr.Error()
	case syncErr != nil:
		message = syncErr.Error()
		log.Printf("google sync: tenant %s %s check failed", tenantID, source)
	}
	if syncErr == nil && !current.caughtUpTo.IsZero() {
		if err := s.state.caughtUp(settle, tenantID, email, source, current.caughtUpTo); err != nil {
			return err
		}
	}
	return s.state.settle(settle, tenantID, email, source, cursor, next, message)
}

func ensureIndexes(ctx context.Context, service *records.Service) error {
	for _, index := range [][2]string{
		{"contacts", "email"}, {"accounts", "domain"},
		{mail.Entity, mail.Thread}, {mail.Entity, "account_id"}, {mail.Entity, unfiledFrom},
	} {
		if _, err := service.RegisterIndex(ctx, index[0], index[1]); err != nil {
			return fmt.Errorf("index %s.%s: %w", index[0], index[1], err)
		}
	}
	return nil
}

// RunDue checks each of a tenant's mailboxes whose time has come: every five
// minutes, sooner while there is more to read, or later when Google asks to
// slow down.
func (s *Syncer) RunDue(ctx context.Context, tenantID string) error {
	due, err := s.state.due(ctx, tenantID, time.Now())
	if err != nil {
		return fmt.Errorf("list due mailboxes: %w", err)
	}
	var failures []error
	for _, one := range due {
		failures = append(failures, s.check(ctx, tenantID, one.email, one.source))
	}
	older, err := s.state.dueOlder(ctx, tenantID, time.Now())
	if err != nil {
		return fmt.Errorf("list older email requests: %w", err)
	}
	for _, email := range older {
		failures = append(failures, s.olderStep(ctx, tenantID, email))
	}
	return errors.Join(failures...)
}
