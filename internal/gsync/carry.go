package gsync

import (
	"context"
	"database/sql"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/rstore"
)

// carryEmails turns the emails up to version 11, kept apart from every list,
// into tasks. Each keeps its id, so it is never brought in twice, and its place
// in the history. One batch is read at a time.
func carryEmails(ctx context.Context, tx *sql.Tx) error {
	const batch = 500
	after := ""
	for {
		ids, err := idsOf(ctx, tx, `SELECT id FROM r_communications WHERE id > ? ORDER BY id LIMIT ?`, after, batch)
		if err != nil {
			return err
		}
		for _, id := range ids {
			email, _, err := records.GetInTx(ctx, tx, "communications", id)
			if err != nil {
				return err
			}
			if _, there, err := records.GetInTx(ctx, tx, mail.Entity, id); err != nil {
				return err
			} else if there {
				continue
			}
			fields, err := asTask(ctx, tx, email.Fields)
			if err != nil {
				return err
			}
			if err := records.InsertInTx(ctx, tx, mail.Entity, id, email.Version, fields); err != nil {
				return err
			}
		}
		if len(ids) < batch {
			break
		}
		after = ids[len(ids)-1]
	}
	for _, statement := range []string{
		`UPDATE events SET entity = ?2 WHERE entity = ?1`,
		`UPDATE timeline_refs SET entity = ?2 WHERE entity = ?1`,
	} {
		if _, err := tx.ExecContext(ctx, statement, "communications", mail.Entity); err != nil {
			return err
		}
	}
	if err := records.EraseEntityInTx(ctx, tx, "communications"); err != nil {
		return err
	}
	// A mailbox no longer connected makes no indexes, and its emails are still read.
	for _, field := range []string{mail.Thread, unfiledFrom} {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO field_indexes (entity, field) VALUES (?, ?)`, mail.Entity, field); err != nil {
			return err
		}
		if err := rstore.EnsureIndex(ctx, tx, mail.Entity, field, false); err != nil {
			return err
		}
	}
	return nil
}

// asTask is an email of an earlier version as a task. A contact or account that
// was deleted since is left off it.
func asTask(ctx context.Context, tx *sql.Tx, email map[string]any) (map[string]any, error) {
	task := map[string]any{"type": mail.Type, "status": objects.StatusCompleted, "name": mail.NoSubject}
	set := func(name string, value any) {
		if value != nil && value != "" {
			task[name] = value
		}
	}
	for name, value := range email {
		switch name {
		case "type", "to", "snippet", "body", "account_id", "account_name", mail.Contacts: // below
		case "subject":
			set("name", value)
		case "from":
			set(mail.From, value)
		case "at":
			set(mail.At, value)
			set("completed_at", value)
		default: // the sync's own, and who saved it when
			set(name, value)
		}
	}
	set(mail.To, joined(stringList(email["to"])))
	set("description", email["snippet"])
	if body, kept := email["body"].(string); kept {
		task[mail.FullText] = true
		set("description", body)
	}
	exists := func(entity, id string) (bool, error) {
		if id == "" {
			return false, nil
		}
		_, found, err := records.GetInTx(ctx, tx, entity, id)
		return found, err
	}
	contacts := []string{}
	for _, id := range stringList(email[mail.Contacts]) {
		if found, err := exists("contacts", id); err != nil {
			return nil, err
		} else if found {
			contacts = append(contacts, id)
		}
	}
	task[mail.Contacts] = contacts
	if len(contacts) > 0 {
		task["contact_id"] = contacts[0]
	}
	account := textOf(email, "account_id")
	if found, err := exists("accounts", account); err != nil {
		return nil, err
	} else if found {
		task["account_id"] = account
	}
	return task, nil
}
