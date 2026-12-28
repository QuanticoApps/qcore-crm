package gsync

import (
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/records"
)

func gmailBody(id, from, to, subject, text string, extra ...string) map[string]any {
	headers := []map[string]string{
		{"name": "Message-ID", "value": "<" + id + "@mail>"},
		{"name": "From", "value": from}, {"name": "To", "value": to},
		{"name": "Subject", "value": subject},
	}
	for i := 0; i+1 < len(extra); i += 2 {
		headers = append(headers, map[string]string{"name": extra[i], "value": extra[i+1]})
	}
	return map[string]any{
		"id": id, "internalDate": "1765000000000",
		"payload": map[string]any{"mimeType": "text/plain", "headers": headers,
			"body": map[string]any{"data": base64.URLEncoding.EncodeToString([]byte(text))}},
	}
}

// deliver makes the messages arrive after the mailbox's current bookmark.
func (f *fixture) deliver(historyID string, messages ...map[string]any) {
	var history []map[string]any
	for _, m := range messages {
		id := m["id"].(string)
		f.google.set("/gmail/v1/users/me/messages/"+id, m)
		history = append(history, map[string]any{"id": historyID, "messagesAdded": []any{map[string]any{"message": map[string]any{"id": id}}}})
	}
	f.google.set("/gmail/v1/users/me/history", map[string]any{"history": history, "historyId": historyID})
}

func (f *fixture) sync() []Connection {
	f.t.Helper()
	connections, err := f.syncer.SyncNow(f.ctx, "acme")
	must(f.t, err)
	return connections
}

func (f *fixture) all(entity string) []records.Record {
	f.t.Helper()
	found, err := f.records.ScanRecords(f.ctx, entity, "", 0)
	must(f.t, err)
	return found
}

// mail is every email stored, as the email calls show it.
func (f *fixture) mail() []records.Record {
	f.t.Helper()
	out := []records.Record{}
	for _, task := range f.all(mail.Entity) {
		if mail.Is(task.Fields) {
			out = append(out, mail.View(task))
		}
	}
	return out
}

func (f *fixture) contact(id, email string) {
	f.t.Helper()
	_, err := f.records.PutRecord(f.ctx, "contacts", id, map[string]any{"email": email, "last_name": "K"}, "test")
	must(f.t, err)
}

func (f *fixture) connectAndStart() {
	f.t.Helper()
	f.connect()
	f.sync() // the first check only bookmarks
}

func TestGmailFilesKnownContactsOnce(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	f.connectAndStart()
	f.deliver("101",
		gmailBody("m1", "Ada <Ada@Lovelace.io>", me, "Hello", "Hi Sam\n\nOn Tue, Sam wrote:\n> old"),
		gmailBody("m2", "stranger@nowhere.dev", me, "Cold pitch", "buy"),
	)
	f.sync()
	f.sync() // the same history again
	stored := f.mail()
	if len(stored) != 1 || len(f.all("contacts")) != 1 {
		t.Fatalf("communications = %+v", stored)
	}
	got := stored[0].Fields
	if got["subject"] != "Hello" || got["snippet"] != "Hi Sam" || got["direction"] != "inbound" || got["body"] != nil {
		t.Fatalf("fields = %+v", got)
	}
	timeline, err := f.records.GetTimeline(f.ctx, "contacts", "c1", 0)
	must(t, err)
	if len(timeline) != 2 { // the contact's own write, then the email
		t.Fatalf("timeline = %+v", timeline)
	}
}

func TestGmailAddsPeopleOnlyAfterAReply(t *testing.T) {
	f := newFixture(t)
	f.connectAndStart()
	on := true
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{AutoAddEmail: &on, StoreBody: &on})
	must(t, err)

	f.deliver("101", gmailBody("m1", "Grace Hopper <grace@navy.mil>", me, "Intro", "hi"))
	f.sync()
	if len(f.all("contacts")) != 0 || len(f.mail()) != 0 {
		t.Fatal("unanswered mail added something")
	}
	f.deliver("102",
		gmailBody("m2", me, "Grace Hopper <grace@navy.mil>, joe@ourco.com, noreply@navy.mil", "Re: Intro", "sure", "References", "<m1@mail>"),
		gmailBody("m3", me, "pal@gmail.com", "Lunch", "?"),
	)
	f.sync()
	contacts, accounts, mail := f.all("contacts"), f.all("accounts"), f.mail()
	if len(contacts) != 1 || contacts[0].Fields["first_name"] != "Grace" || contacts[0].Fields["last_name"] != "Hopper" {
		t.Fatalf("contacts = %+v", contacts)
	}
	if len(accounts) != 1 || accounts[0].Fields["domain"] != "navy.mil" {
		t.Fatalf("accounts = %+v", accounts)
	}
	if len(mail) != 1 || mail[0].Fields["body"] != "sure" || mail[0].Fields["direction"] != "outbound" {
		t.Fatalf("mail = %+v", mail)
	}
}

func TestGmailSkipsDrafts(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	f.connectAndStart()
	draft := gmailBody("m1", me, "ada@lovelace.io", "half written", "um")
	draft["labelIds"] = []string{"DRAFT"}
	f.deliver("101", draft)
	f.sync()
	if len(f.mail()) != 0 {
		t.Fatal("draft was stored")
	}
}

func TestWithdrawnAccessAsksToReconnect(t *testing.T) {
	f := newFixture(t)
	f.connectAndStart()
	f.google.set("/gmail/v1/users/me/history", http.StatusUnauthorized)
	connections := f.sync()
	if !connections[0].NeedsReconnect {
		t.Fatalf("connection = %+v", connections[0])
	}
	f.connect()
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(t, err)
	if connections[0].NeedsReconnect {
		t.Fatal("reconnect did not clear the flag")
	}
}

func TestSameEmailInTwoMailboxesIsStoredOnce(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	f.connect()
	f.google.set("/gmail/v1/users/me/profile", map[string]any{"emailAddress": "kim@ourco.com", "historyId": "100"})
	f.connect()
	f.sync()
	f.deliver("101", gmailBody("m1", "ada@lovelace.io", me+", kim@ourco.com", "Hello", "hi"))
	f.sync()
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(t, err)
	if len(connections) != 2 || len(f.mail()) != 1 {
		t.Fatalf("connections = %d communications = %d", len(connections), len(f.mail()))
	}
}

func TestDueMailboxesRunByThemselvesThenWait(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	f.connect()
	must(t, f.syncer.RunDue(f.ctx, "acme")) // bookmarks
	f.deliver("101", gmailBody("m1", "ada@lovelace.io", me, "Hello", "hi"))
	must(t, f.syncer.RunDue(f.ctx, "acme"))
	if len(f.mail()) != 0 {
		t.Fatal("ran again before it was due")
	}
}

func TestSlowDownIsRecorded(t *testing.T) {
	f := newFixture(t)
	f.connectAndStart()
	f.google.set("/gmail/v1/users/me/history", http.StatusTooManyRequests)
	if got := f.sync()[0].Sources[0].LastError; got != "google asked to slow down" {
		t.Fatalf("last error = %q", got)
	}
}
