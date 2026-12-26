package gsync

import (
	"context"
	"database/sql"
	"testing"

	"github.com/fastcrm/qcore/internal/records"
)

// noNewContacts stands in for a validation rule that turns a new contact down.
type noNewContacts struct{}

func (noNewContacts) After(context.Context, *sql.Tx, records.Change) error { return nil }

func (noNewContacts) Before(_ context.Context, _ *sql.Tx, change *records.Change) error {
	if change.Entity == "contacts" && change.Op == "create" {
		return &records.Rejected{Status: 422, Message: "title: is required"}
	}
	return nil
}

func TestARuleRefusingAContactDoesNotStallSync(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	f.connectAndStart()
	on := true
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{AutoAddEmail: &on})
	must(t, err)
	f.records.Use(noNewContacts{})
	f.deliver("101",
		gmailBody("m1", me, "grace@navy.mil", "Hello", "hi"),
		gmailBody("m2", "ada@lovelace.io", me, "Still here", "yes"),
	)
	connections := f.sync()
	for _, source := range connections[0].Sources {
		if source.LastError != "" {
			t.Fatalf("sync stopped: %s", source.LastError)
		}
	}
	mail := f.all("communications")
	// The refused person's mail is still filed under their company.
	if len(mail) != 2 || len(f.all("contacts")) != 1 {
		t.Fatalf("mail = %+v", mail)
	}

	skipped, err := f.syncer.Skipped(f.ctx, "acme")
	must(t, err)
	if len(skipped) != 1 || skipped[0].Email != "grace@navy.mil" || skipped[0].Reason != "title: is required" {
		t.Fatalf("skipped = %+v", skipped)
	}
	// The rule still stands, so adding is refused and the entry stays.
	if err := f.syncer.AddSkipped(f.ctx, "acme", "grace@navy.mil"); err == nil {
		t.Fatal("added past the rule")
	}
}

func TestASkippedPersonCanBeAddedOnceTheRuleAllows(t *testing.T) {
	f := newFixture(t)
	f.connectAndStart()
	on := true
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{AutoAddEmail: &on})
	must(t, err)
	rule := &toggle{on: true}
	f.records.Use(rule)
	f.deliver("101", gmailBody("m1", me, "grace@navy.mil", "Hello", "hi"))
	f.sync()
	rule.on = false
	must(t, f.syncer.AddSkipped(f.ctx, "acme", "grace@navy.mil"))
	contacts, mail := f.all("contacts"), f.all("communications")
	if len(contacts) != 1 || len(mail) != 1 || len(stringList(mail[0].Fields["resolved_contact_ids"])) != 1 {
		t.Fatalf("contacts = %+v, mail = %+v", contacts, mail)
	}
	if left, _ := f.syncer.Skipped(f.ctx, "acme"); len(left) != 0 {
		t.Fatalf("still skipped: %+v", left)
	}
}

type toggle struct{ on bool }

func (*toggle) After(context.Context, *sql.Tx, records.Change) error { return nil }

func (r *toggle) Before(ctx context.Context, tx *sql.Tx, change *records.Change) error {
	if !r.on {
		return nil
	}
	return noNewContacts{}.Before(ctx, tx, change)
}

func TestADismissedPersonStaysOffTheList(t *testing.T) {
	f := newFixture(t)
	must(t, f.syncer.state.skip(f.ctx, "acme", Skipped{Email: "grace@navy.mil"}))
	must(t, f.syncer.Dismiss(f.ctx, "acme", "Grace@navy.mil"))
	must(t, f.syncer.state.skip(f.ctx, "acme", Skipped{Email: "grace@navy.mil"}))
	if left, _ := f.syncer.Skipped(f.ctx, "acme"); len(left) != 0 {
		t.Fatalf("came back: %+v", left)
	}
}
