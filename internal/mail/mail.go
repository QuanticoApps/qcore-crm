// Package mail is how an email is kept: as a row on Tasks, of type Email. The
// row's fields hold what a person reads. What only the sync needs is kept beside
// them, undeclared, so no column shows it.
package mail

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/fastcrm/qcore/internal/records"
)

const (
	Entity    = "tasks"
	Type      = "Email" // of the type field
	Source    = "gmail" // of every write the sync makes
	NoSubject = "(no subject)"

	// Fields of Tasks that only emails fill in.
	From = "email_from" // an address
	To   = "email_to"   // addresses, with Between between them
	// Kept beside them.
	At       = "email_at"             // when it was sent; completed_at is the same until the task is opened again
	Thread   = "thread_id"            // the conversation it belongs to
	FullText = "full_text"            // true when the description is the whole text, not a preview
	Contacts = "resolved_contact_ids" // every contact it is on; contact_id is the first
	Between  = ", "
)

const maxPreview = 200

// Is reports whether a task is an email.
func Is(fields map[string]any) bool { return fields["type"] == Type }

// Synced reports whether a task is an email that came from a mailbox, rather
// than one a person wrote down.
func Synced(fields map[string]any) bool { return Is(fields) && fields[Thread] != nil }

// Filing reports whether the CRM itself is writing an email: bringing it in, or
// putting it on a contact or account. What an owner asks of tasks people write
// (rules, required fields, limits) does not hold there: it would lose the email,
// or keep a contact from being saved.
func Filing(c *records.Change) bool {
	return c.Entity == Entity && c.New != nil && Synced(c.New) && c.Source == Source
}

// Recipients are the addresses an email went to.
func Recipients(fields map[string]any) []string {
	to, _ := fields[To].(string)
	if to == "" {
		return []string{}
	}
	return strings.Split(to, Between)
}

// Preview is the start of a text on one line.
func Preview(text string) string {
	return Cut(strings.Join(strings.Fields(text), " "), maxPreview)
}

// Cut shortens a text to a number of characters.
func Cut(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}

// View is an email in the form the email calls answer with. Its id is its
// task's.
func View(task records.Record) records.Record {
	fields := map[string]any{"type": "email", "to": Recipients(task.Fields)}
	for as, name := range map[string]string{
		"subject": "name", "from": From, "contact_id": "contact_id", "account_id": "account_id", "status": "status",
	} {
		if value, ok := task.Fields[name]; ok {
			fields[as] = value
		}
	}
	if fields["subject"] == NoSubject {
		fields["subject"] = ""
	}
	text, _ := task.Fields["description"].(string)
	fields["snippet"] = Preview(text)
	if task.Fields[FullText] == true {
		fields["body"] = text
	}
	for _, name := range []string{At, "completed_at", "created_at"} { // one written down by hand has no time of its own
		if at, _ := task.Fields[name].(string); at != "" {
			fields["at"] = at
			break
		}
	}
	for _, name := range []string{Thread, "direction", "mailbox", Contacts, "unfiled_from", "unfiled_name",
		"created_at", "created_by", "updated_at", "updated_by"} {
		if value, ok := task.Fields[name]; ok {
			fields[name] = value
		}
	}
	task.Fields = fields
	return task
}

// Place puts an email on these contacts and this account, and nowhere else.
func Place(fields map[string]any, contactIDs []string, accountID string) {
	for _, name := range []string{"unfiled_from", "unfiled_name", "contact_id", "account_id"} {
		delete(fields, name)
	}
	if len(contactIDs) > 0 {
		fields["contact_id"] = contactIDs[0]
	}
	if accountID != "" {
		fields["account_id"] = accountID
	}
	fields[Contacts] = slices.Clone(contactIDs)
	if contactIDs == nil {
		fields[Contacts] = []string{}
	}
}
