package gsync

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// A mailbox can also bring in email that matches nobody. Such an email is
// unfiled: it carries the outside person it is with in these two fields until
// it is attached to a contact or account, which takes them off.
const (
	unfiledFrom = "unfiled_from" // their address, lowercased
	unfiledName = "unfiled_name" // their name, when the email gave one
)

func isUnfiled(fields map[string]any) bool { return textOf(fields, unfiledFrom) != "" }

func textOf(fields map[string]any, name string) string {
	text, _ := fields[name].(string)
	return text
}

// stranger is the outside person an email that matches nobody is with: who
// sent it, or who we sent it to. It is false for email that is never kept:
// from robots, skipped domains, newsletters and mailing lists, or among us.
func (i identity) stranger(m message) (person, bool) {
	if sender := i.external([]person{m.from}); len(sender) > 0 {
		return sender[0], !m.bulk
	}
	if !i.addresses[m.from.email] && !i.own[domainOf(m.from.email)] {
		return person{}, false
	}
	if others := i.external(m.to); len(others) > 0 {
		return others[0], true
	}
	return person{}, false
}

const unfiledWhere = ` FROM "r_tasks" WHERE json_extract(_extra, '$.unfiled_from') IS NOT NULL`

func noTable(err error) bool { return err != nil && strings.Contains(err.Error(), "no such table") }

// unfiledIDs lists every unfiled email, or one person's, newest first.
func unfiledIDs(ctx context.Context, tx *sql.Tx, clause string, args ...any) ([]string, error) {
	return idsOf(ctx, tx, `SELECT id`+unfiledWhere+clause, args...)
}

// idsOf reads a query for ids. A table never made has none.
func idsOf(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if noTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

const fromPerson = ` AND json_extract(_extra, '$.unfiled_from') = ?`

// claims is the record hook that files a person's unfiled email on them once a
// contact has their address, whoever or whatever saved the contact. It also
// keeps the email itself in step when its task is changed or deleted.
type claims struct{ records *records.Service }

// Before follows a change of contact or account on an email's task. A person
// who picks a contact or an account puts the email there and nowhere else.
func (claims) Before(ctx context.Context, tx *sql.Tx, change *records.Change) error {
	if change.Op == "delete" {
		return takeOff(ctx, tx, change.Entity, change.ID)
	}
	if change.Entity != mail.Entity || change.Op != "update" || !mail.Is(change.Old) || change.Source == mail.Source {
		return nil
	}
	if mail.Synced(change.Old) && !mail.Is(change.New) {
		return &records.Rejected{Status: http.StatusBadRequest, Message: "type: an email from Gmail stays an Email"}
	}
	was, contact := textOf(change.Old, "contact_id"), textOf(change.New, "contact_id")
	account := textOf(change.New, "account_id")
	if change.Old[mail.Contacts] == nil || was == contact && account == textOf(change.Old, "account_id") {
		return nil
	}
	on := stringList(change.New[mail.Contacts])
	if was != contact {
		if on = nil; contact != "" {
			on = []string{contact}
			if account == "" { // a contact alone brings its own account
				person, _, err := records.GetInTx(ctx, tx, "contacts", contact)
				if err != nil {
					return err
				}
				account = textOf(person.Fields, "account_id")
			}
		}
	}
	if len(on) == 0 && account == "" && isUnfiled(change.Old) {
		return nil
	}
	mail.Place(change.New, on, account)
	return nil
}

// takeOff takes a contact or account that is about to be deleted off its
// emails, which stay. An email goes to the next contact it is on. The emails
// themselves are not edited: they may be thousands, so their history and Last
// modified stay as they were.
func takeOff(ctx context.Context, tx *sql.Tx, entity, id string) error {
	const emails = ` AND f_type = 'Email' AND json_extract(_extra, '$.thread_id') IS NOT NULL`
	if entity == "accounts" {
		_, err := tx.ExecContext(ctx, `UPDATE r_tasks SET f_account_id = NULL, f_account_name = NULL,
			_extra = json_remove(_extra, '$.account_name') WHERE f_account_id = ?`+emails, id)
		return tidied(err)
	}
	if entity != "contacts" {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(json_extract(_extra, '$.resolved_contact_ids'), '[]') FROM r_tasks WHERE f_contact_id = ?`+emails, id)
	if err != nil {
		return tidied(err)
	}
	defer rows.Close()
	on := map[string][]string{} // email to its other contacts
	for rows.Next() {
		var email, list string
		var contacts []string
		if err := rows.Scan(&email, &list); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(list), &contacts); err != nil {
			return err
		}
		on[email] = slices.DeleteFunc(contacts, func(one string) bool { return one == id })
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	names := map[string]*string{} // of contacts looked up; nil for one that is gone
	for email, contacts := range on {
		var next, name any
		for len(contacts) > 0 {
			first := contacts[0]
			if _, known := names[first]; !known {
				contact, found, err := records.GetInTx(ctx, tx, "contacts", first)
				if err != nil {
					return err
				}
				if names[first] = nil; found {
					text := textOf(contact.Fields, "name")
					names[first] = &text
				}
			}
			if names[first] != nil {
				next, name = first, *names[first]
				break
			}
			contacts = contacts[1:]
		}
		list, err := json.Marshal(append([]string{}, contacts...))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE r_tasks SET f_contact_id = ?2, f_contact_name = ?3,
			_extra = json_set(json_remove(_extra, '$.contact_name'), '$.resolved_contact_ids', json(?4)) WHERE id = ?1`, email, next, name, string(list)); err != nil {
			return err
		}
	}
	return nil
}

func tidied(err error) error {
	if noTable(err) {
		return nil
	}
	return err
}

func (c claims) After(ctx context.Context, tx *sql.Tx, change records.Change) error {
	if change.Entity == mail.Entity && change.Op == "delete" && mail.Synced(change.Old) {
		// Deleting an email leaves nothing of it, in the history either.
		return records.EraseRowInTx(ctx, tx, mail.Entity, change.ID)
	}
	email := strings.ToLower(strings.TrimSpace(textOf(change.New, "email")))
	if change.Entity != "contacts" || email == "" {
		return nil
	}
	ids, err := unfiledIDs(ctx, tx, fromPerson, email)
	if err != nil {
		return err
	}
	return attachInTx(ctx, tx, c.records, ids, []string{change.ID}, textOf(change.New, "account_id"))
}

func attachInTx(ctx context.Context, tx *sql.Tx, service *records.Service, ids, contactIDs []string, accountID string) error {
	for _, id := range ids {
		email, found, err := records.GetInTx(ctx, tx, mail.Entity, id)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		mail.Place(email.Fields, contactIDs, accountID)
		if _, err := service.PutInTx(ctx, tx, mail.Entity, id, email.Fields, mail.Source); err != nil {
			return err
		}
	}
	return nil
}

// attachment is where an email goes: a contact, an account, or both. A contact
// alone brings its own account, as the sync does.
type attachment struct {
	ContactID  string `json:"contact_id"`
	AccountID  string `json:"account_id"`
	SamePerson bool   `json:"same_person"` // also that person's other unfiled emails
}

// attach files an email, unfiled or already filed elsewhere, and says how many it moved.
func attach(ctx context.Context, t *platform.Tenant, id string, to attachment) (int, error) {
	if to.ContactID == "" && to.AccountID == "" {
		return 0, platform.BadRequest("give a contact_id, an account_id or both")
	}
	ids := []string{id}
	err := t.DB.Update(ctx, func(tx *sql.Tx) error {
		email, found, err := records.GetInTx(ctx, tx, mail.Entity, id)
		if err != nil && !noTable(err) {
			return err
		}
		if !found || !mail.Is(email.Fields) {
			return platform.NotFound("email not found")
		}
		var contactIDs []string
		accountID := to.AccountID
		if to.ContactID != "" {
			contact, found, err := records.GetInTx(ctx, tx, "contacts", to.ContactID)
			if err != nil {
				return err
			}
			if !found {
				return platform.BadRequest("there is no contact with that contact_id")
			}
			contactIDs = []string{to.ContactID}
			if accountID == "" {
				accountID = textOf(contact.Fields, "account_id")
			}
		}
		if to.AccountID != "" {
			if _, found, err := records.GetInTx(ctx, tx, "accounts", to.AccountID); err != nil {
				return err
			} else if !found {
				return platform.BadRequest("there is no account with that account_id")
			}
		}
		if to.SamePerson && isUnfiled(email.Fields) {
			// The email itself is among them.
			if ids, err = unfiledIDs(ctx, tx, fromPerson, textOf(email.Fields, unfiledFrom)); err != nil {
				return err
			}
		}
		return attachInTx(ctx, tx, t.Records, ids, contactIDs, accountID)
	})
	return len(ids), err
}

// unfiledEmail is one row of the Unfiled list. FirstName and LastName are what
// a new contact for the person would be called.
type unfiledEmail struct {
	records.Record
	From       string `json:"person"`
	Name       string `json:"person_name"`
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	SamePerson int    `json:"same_person"` // that person's unfiled emails, this one included
}

type unfiledPage struct {
	Emails     []unfiledEmail `json:"emails"`
	Total      int            `json:"total"` // that match the search
	Page       int            `json:"page"`
	TotalPages int            `json:"total_pages"`
	On         bool           `json:"on"` // a mailbox brings such email in now
}

var likeText = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func listUnfiled(ctx context.Context, t *platform.Tenant, search string, page, size int) (unfiledPage, error) {
	size = min(max(size, 1), 100)
	out := unfiledPage{Emails: []unfiledEmail{}, Page: min(max(page, 1), 1_000_000)}
	clause, args := "", []any{}
	if search != "" {
		var parts []string
		for _, column := range []string{`json_extract(_extra, '$.unfiled_from')`, `json_extract(_extra, '$.unfiled_name')`, "f_name", "f_description"} {
			parts = append(parts, column+` LIKE ? ESCAPE '\'`)
			args = append(args, "%"+likeText.Replace(search)+"%")
		}
		clause = " AND (" + strings.Join(parts, " OR ") + ")"
	}
	err := t.DB.View(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+unfiledWhere+clause, args...).Scan(&out.Total); err != nil {
			if noTable(err) {
				return nil
			}
			return err
		}
		ids, err := unfiledIDs(ctx, tx, clause+` ORDER BY json_extract(_extra, '$.email_at') DESC, id LIMIT ? OFFSET ?`,
			append(args, size, (out.Page-1)*size)...)
		if err != nil {
			return err
		}
		for _, id := range ids {
			email, _, err := records.GetInTx(ctx, tx, mail.Entity, id)
			if err != nil {
				return err
			}
			one := unfiledEmail{Record: mail.View(email), From: textOf(email.Fields, unfiledFrom), Name: textOf(email.Fields, unfiledName)}
			one.FirstName, one.LastName = splitName(one.Name, one.From)
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+unfiledWhere+fromPerson, one.From).Scan(&one.SamePerson); err != nil {
				return err
			}
			out.Emails = append(out.Emails, one)
		}
		return nil
	})
	out.TotalPages = (out.Total + size - 1) / size
	return out, err
}

// eraseUnfiled removes one unfiled email for good, or all of them when id is
// "", and says how many. An email that has been filed is never touched.
func eraseUnfiled(ctx context.Context, t *platform.Tenant, id string) (int, error) {
	clause, args := "", []any{}
	if id != "" {
		clause, args = " AND id = ?", []any{id}
	}
	count := 0
	err := t.DB.Update(ctx, func(tx *sql.Tx) error {
		ids, err := unfiledIDs(ctx, tx, clause, args...)
		if err != nil {
			return err
		}
		for _, one := range ids {
			if err := records.EraseRowInTx(ctx, tx, mail.Entity, one); err != nil {
				return err
			}
		}
		count = len(ids)
		return nil
	})
	if err == nil && id != "" && count == 0 {
		err = platform.NotFound("no unfiled email has that id")
	}
	return count, err
}

func unfiledRoutes(app *platform.App, s *Syncer) {
	app.Hook(func(t *platform.Tenant) records.Hook { return claims{t.Records} })
	app.Handle("GET", "/emails/unfiled", platform.SignedIn, func(r *platform.Request) (any, error) {
		page, err := listUnfiled(r.Context(), r.Tenant, r.URL.Query().Get("search"), r.Int("page", 1), r.Int("page_size", 20))
		if err != nil {
			return nil, err
		}
		connections, err := s.state.connections(r.Context(), r.Tenant.ID)
		for _, connection := range connections {
			page.On = page.On || connection.KeepUnmatched
		}
		return page, err
	})
	app.Handle("POST", "/emails/{id}/attach", platform.SignedIn, func(r *platform.Request) (any, error) {
		var to attachment
		if err := r.Decode(&to); err != nil {
			return nil, err
		}
		count, err := attach(r.Context(), r.Tenant, r.PathValue("id"), to)
		return map[string]int{"attached": count}, err
	})
	erase := func(r *platform.Request) (any, error) {
		count, err := eraseUnfiled(r.Context(), r.Tenant, r.PathValue("id"))
		return platform.Status{Code: http.StatusOK, Body: map[string]int{"deleted": count}}, err
	}
	app.Handle("DELETE", "/emails/unfiled", platform.SignedIn, erase)
	app.Handle("DELETE", "/emails/unfiled/{id}", platform.SignedIn, erase)
}
