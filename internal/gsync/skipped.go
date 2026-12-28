package gsync

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/records"
)

// Skipped is a person sync wanted to add and one of the organisation's own
// rules turned down.
type Skipped struct {
	Email  string    `json:"email"`
	Name   string    `json:"name"`
	What   string    `json:"what"` // "contact", or "account" when their company was refused
	Reason string    `json:"reason"`
	SeenAt time.Time `json:"seen_at"`
}

var errNotSkipped = errors.New("that address is not in the skipped list")

func (s *stateStore) skip(ctx context.Context, tenant string, one Skipped) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO skipped (tenant, email, name, what, reason, seen_at)
SELECT ?1, ?2, ?3, ?4, ?5, ?6 WHERE NOT EXISTS (SELECT 1 FROM dismissed WHERE tenant = ?1 AND email = ?2)
ON CONFLICT (tenant, email) DO UPDATE SET name = excluded.name, what = excluded.what,
  reason = excluded.reason, seen_at = excluded.seen_at`,
		tenant, one.Email, one.Name, one.What, one.Reason, one.SeenAt.Unix())
	return err
}

func (s *stateStore) skipped(ctx context.Context, tenant string) ([]Skipped, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT email, name, what, reason, seen_at FROM skipped WHERE tenant = ? ORDER BY seen_at DESC, email`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Skipped{}
	for rows.Next() {
		var one Skipped
		var seen int64
		if err := rows.Scan(&one.Email, &one.Name, &one.What, &one.Reason, &seen); err != nil {
			return nil, err
		}
		one.SeenAt = time.Unix(seen, 0).UTC()
		out = append(out, one)
	}
	return out, rows.Err()
}

func (s *stateStore) unskip(ctx context.Context, tenant, email string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM skipped WHERE tenant = ? AND email = ?`, tenant, email)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

// refusal is a rule turning down the company or the person.
type refusal struct {
	what string
	err  *records.Rejected
}

func (r *refusal) Error() string { return r.err.Error() }
func (r *refusal) Unwrap() error { return r.err }

func refusedOr(what string, err error) error {
	var rejected *records.Rejected
	if errors.As(err, &rejected) {
		return &refusal{what, rejected}
	}
	return fmt.Errorf("add %s: %w", what, err)
}

// add creates a contact, and their company first when there is none. It returns
// whatever exists afterwards, so a refused contact keeps its new company.
func add(ctx context.Context, service *records.Service, p person, accountID, source string) (account, contact string, err error) {
	domain := domainOf(p.email)
	if accountID == "" && !freeMail[domain] {
		label, _, _ := strings.Cut(domain, ".")
		created, err := service.CreateRecord(ctx, "accounts",
			map[string]any{"name": capitalize(label), "domain": domain}, source)
		if err != nil {
			return "", "", refusedOr("account", err)
		}
		accountID = created.ID
	}
	first, last := splitName(p.name, p.email)
	fields := map[string]any{"email": p.email, "last_name": last}
	if accountID != "" {
		fields["account_id"] = accountID
	}
	if first != "" {
		fields["first_name"] = first
	}
	created, err := service.CreateRecord(ctx, "contacts", fields, source)
	if err != nil {
		return accountID, "", refusedOr("contact", err)
	}
	return accountID, created.ID, nil
}

// remember notes a refused person for the skipped list and lets sync carry on.
// Any other error is returned.
func (s *Syncer) remember(ctx context.Context, tenant string, p person, err error) error {
	var turnedDown *refusal
	if !errors.As(err, &turnedDown) {
		return err
	}
	log.Printf("google sync: tenant %s: a rule refused a new %s", tenant, turnedDown.what)
	return s.state.skip(ctx, tenant, Skipped{
		Email: p.email, Name: p.name, What: turnedDown.what, Reason: turnedDown.err.Message, SeenAt: time.Now(),
	})
}

// Skipped lists who sync could not add.
func (s *Syncer) Skipped(ctx context.Context, tenantID string) ([]Skipped, error) {
	return s.state.skipped(ctx, tenantID)
}

// Dismiss drops someone from the list for good. Sync still adds them if a
// later email passes the rules.
func (s *Syncer) Dismiss(ctx context.Context, tenantID, email string) error {
	email = strings.ToLower(email)
	found, err := s.state.unskip(ctx, tenantID, email)
	if err == nil && !found {
		err = errNotSkipped
	}
	if err != nil {
		return err
	}
	_, err = s.state.db.ExecContext(ctx, `INSERT OR IGNORE INTO dismissed (tenant, email) VALUES (?, ?)`, tenantID, email)
	return err
}

// AddSkipped tries a skipped person again, under today's rules, and files their
// company's earlier mail on them.
func (s *Syncer) AddSkipped(ctx context.Context, tenantID, email string) error {
	email = strings.ToLower(email)
	defer s.lock(tenantID, "match")()
	list, err := s.state.skipped(ctx, tenantID)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(list, func(one Skipped) bool { return one.Email == email })
	if at < 0 {
		return errNotSkipped
	}
	service, err := s.open(ctx, tenantID)
	if err != nil {
		return err
	}
	if err := ensureIndexes(ctx, service); err != nil {
		return err
	}
	contacts, err := lookup(ctx, service, "contacts", "email", email)
	if err != nil {
		return err
	}
	if len(contacts) == 0 {
		p := person{email: email, name: list[at].Name, written: email}
		accountID := ""
		if domain := domainOf(email); !freeMail[domain] {
			accounts, err := lookup(ctx, service, "accounts", "domain", domain, "www."+domain)
			if err != nil {
				return err
			}
			if len(accounts) > 0 {
				accountID = accounts[0].ID
			}
		}
		accountID, contactID, err := add(ctx, service, p, accountID, sourceGmail)
		if err != nil {
			if noted := s.remember(ctx, tenantID, p, err); noted != nil {
				return noted
			}
			return err
		}
		if err := fileEarlier(ctx, service, email, accountID, contactID); err != nil {
			return err
		}
	}
	_, err = s.state.unskip(ctx, tenantID, email)
	return err
}

// fileEarlier links the company's stored mail to a contact added late.
func fileEarlier(ctx context.Context, service *records.Service, email, accountID, contactID string) error {
	if accountID == "" {
		return nil
	}
	tasks, err := service.IndexLookup(ctx, mail.Entity, "account_id", accountID, 0)
	if err != nil {
		return err
	}
	for _, one := range tasks {
		people := append(mail.Recipients(one.Fields), textOf(one.Fields, mail.From))
		on := stringList(one.Fields[mail.Contacts])
		if !mail.Synced(one.Fields) || !slices.Contains(people, email) || slices.Contains(on, contactID) {
			continue
		}
		mail.Place(one.Fields, append(on, contactID), accountID)
		if _, err := service.PutRecord(ctx, mail.Entity, one.ID, one.Fields, sourceGmail); err != nil {
			return err
		}
	}
	return nil
}
