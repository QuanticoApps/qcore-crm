package gsync

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/records"
)

func (f *fixture) exec(statement string, args ...any) {
	f.t.Helper()
	_, engine, err := f.manager.Service(f.ctx, "acme")
	must(f.t, err)
	must(f.t, engine.Update(f.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(f.ctx, statement, args...)
		return err
	}))
}

// task reads an email by the id Gmail gave it.
func (f *fixture) task(message string) map[string]any {
	f.t.Helper()
	found, ok, err := f.records.GetRecord(f.ctx, mail.Entity, recordID("gm_", message+"@mail"))
	must(f.t, err)
	if !ok {
		return nil
	}
	return found.Fields
}

// change saves one email's task the way a person does.
func (f *fixture) change(message string, values map[string]any) error {
	fields := f.task(message)
	for name, value := range values {
		if fields[name] = value; value == nil {
			delete(fields, name)
		}
	}
	_, err := f.records.PutRecord(f.ctx, mail.Entity, recordID("gm_", message+"@mail"), fields, "api")
	return err
}

func on(fields map[string]any) []string {
	return append([]string{textOf(fields, "contact_id"), textOf(fields, "account_id")}, stringList(fields[mail.Contacts])...)
}

func TestAnEmailComesInAsACompletedTask(t *testing.T) {
	f, tenant := keeping(t)
	// What the owner asks of tasks people write.
	f.exec(`UPDATE m_objects_fields SET data = json_set(data, '$.is_required', json('true')) WHERE entity = 'tasks' AND name = 'due_date'`)
	f.exec(`UPDATE m_objects_fields SET data = json_set(data, '$.max_length', 3) WHERE entity = 'tasks' AND name = 'name'`)
	f.exec(`INSERT INTO m_rules (id, entity, doc) VALUES ('r', 'tasks', '{"id":"r","name":"None","entity":"tasks","enabled":true,
		"trigger_on_create":true,"trigger_on_update":true,"condition_logic":"AND","conditions":[],"actions":[{"type":"BLOCK_SAVE"}]}')`)
	_, err := f.records.PutRecord(f.ctx, "accounts", "a1", map[string]any{"name": "Lovelace"}, "test")
	must(t, err)
	_, err = f.records.PutRecord(f.ctx, "contacts", "c1", map[string]any{"last_name": "L", "email": "ada@lovelace.io", "account_id": "a1"}, "test")
	must(t, err)
	f.contact("c2", "bob@lovelace.io")
	f.deliver("101",
		gmailBody("m1", "Ada <ada@lovelace.io>", me+", Bob <bob@lovelace.io>", "Hello", "Hi\n\nall"),
		gmailBody("m2", "grace@navy.mil", me, "", "who?"))
	f.sync()
	got := f.task("m1")
	want := map[string]any{"type": "Email", "status": "Completed", "name": "Hello", "description": "Hi all", "email_from": "ada@lovelace.io",
		"email_to": me + ", bob@lovelace.io", "completed_at": "2025-12-06T05:46:40Z", "contact_id": "c1", "account_id": "a1", "account_name": "Lovelace"}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %v, want %v", name, got[name], value)
		}
	}
	if !slices.Equal(on(got), []string{"c1", "a1", "c1", "c2"}) {
		t.Errorf("on %v", on(got))
	}
	if unfiled := f.task("m2"); unfiled["name"] != mail.NoSubject || !isUnfiled(unfiled) || unfiled["contact_id"] != nil {
		t.Errorf("unfiled = %v", unfiled)
	}
	// A contact's or account's list has the email, whether or not the Contact column names them.
	for _, id := range []string{"c1", "c2", "a1", "nobody"} {
		found, err := f.records.Query(f.ctx, mail.Entity, records.QueryRequest{On: id, OnLists: []string{mail.Contacts}})
		must(t, err)
		if want := map[bool]int{true: 0, false: 1}[id == "nobody"]; len(found.Records) != want {
			t.Errorf("on %s: %d rows, want %d", id, len(found.Records), want)
		}
	}
	// The rule holds for a person's edit, not for filing.
	if err := f.change("m1", map[string]any{"description": "x"}); err == nil {
		t.Error("a rule on tasks did not hold for a person")
	}
	if _, err := attach(f.ctx, tenant, recordID("gm_", "m2@mail"), attachment{ContactID: "c2"}); err != nil {
		t.Error(err)
	}
}

func TestChangingAnEmailsTaskMovesTheEmail(t *testing.T) {
	f, tenant := keeping(t)
	_, err := f.records.PutRecord(f.ctx, "accounts", "a1", map[string]any{"name": "Navy"}, "test")
	must(t, err)
	_, err = f.records.PutRecord(f.ctx, "contacts", "c3", map[string]any{"last_name": "G", "account_id": "a1"}, "test")
	must(t, err)
	f.contact("c1", "ada@lovelace.io")
	f.contact("c2", "bob@lovelace.io")
	f.deliver("101",
		gmailBody("m1", "ada@lovelace.io", me+", bob@lovelace.io", "Both", "x"),
		gmailBody("m2", "grace@navy.mil", me, "Grace", "x"), gmailBody("m3", "joe@else.example", me, "Joe", "x"))
	f.sync()

	// An unfiled email given a contact is filed, on the contact's account too.
	must(t, f.change("m2", map[string]any{"contact_id": "c3"}))
	if got := f.task("m2"); isUnfiled(got) || !slices.Equal(on(got), []string{"c3", "a1", "c3"}) || f.unfiled(tenant).Total != 1 {
		t.Fatalf("filed by hand = %v", got)
	}
	must(t, f.change("m2", map[string]any{"contact_id": nil}))
	if got := f.task("m2"); !slices.Equal(on(got), []string{"", "a1"}) {
		t.Fatalf("contact taken off = %v", on(got))
	}
	// Any other edit of an unfiled email leaves it unfiled.
	must(t, f.change("m3", map[string]any{"name": "Joe asks", "status": "Open"}))
	if f.unfiled(tenant).Total != 1 {
		t.Fatal("an edit filed an email")
	}
	var refused *records.Rejected
	if err := f.change("m1", map[string]any{"type": "Task"}); !errors.As(err, &refused) || refused.Status != 400 {
		t.Fatalf("an email became a task: %v", err)
	}

	// A deleted contact leaves the email to the next one it is on.
	must(t, f.records.RegisterRelation(f.ctx, "tasks", "contact_id", "contacts"))
	_, err = f.records.DeleteRecord(f.ctx, "contacts", "c1", "api", true)
	must(t, err)
	if got := f.task("m1"); !slices.Equal(on(got), []string{"c2", "", "c2"}) || got["completed_at"] == nil {
		t.Fatalf("after its contact went = %v", got)
	}

	_, err = f.records.DeleteRecord(f.ctx, "accounts", "a1", "api", true)
	must(t, err)
	if got := f.task("m2"); !slices.Equal(on(got), []string{"", ""}) || got["account_name"] != nil {
		t.Fatalf("after its account went = %v", got)
	}
	_, err = f.records.DeleteRecord(f.ctx, "contacts", "c2", "api", true)
	must(t, err)
	if got := f.task("m1"); !slices.Equal(on(got), []string{"", ""}) || got["contact_name"] != nil || got["name"] != "Both" {
		t.Fatalf("after both contacts went = %v", got)
	}

	// Deleting an email leaves nothing of it.
	_, err = f.records.DeleteRecord(f.ctx, mail.Entity, recordID("gm_", "m3@mail"), "api", true)
	must(t, err)
	left := 0
	must(t, tenant.DB.View(f.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM events WHERE fields LIKE '%Joe%' OR id = ?`, recordID("gm_", "m3@mail")).Scan(&left)
	}))
	if left != 0 || f.unfiled(tenant).Total != 0 {
		t.Fatalf("left in the history: %d", left)
	}
}

// Emails up to version 11 were kept apart. They become tasks, and lose nothing.
func TestEarlierEmailsBecomeTasks(t *testing.T) {
	f, tenant := keeping(t)
	f.contact("c1", "ada@lovelace.io")
	f.contact("c2", "bob@lovelace.io")
	_, err := f.records.PutRecord(f.ctx, "accounts", "a1", map[string]any{"name": "Navy"}, "test")
	must(t, err)
	old := map[string]map[string]any{
		"m1": {"subject": "Hello", "snippet": "Hi there", "contacts": []any{"gone", "c2", "c1"}},
		"m2": {"subject": "", "snippet": "Hi all", "body": "Hi\n\nall", "contacts": []any{}, "account_id": "a1", "to": []any{me, "x@y.example"}},
		"m3": {"subject": "Who", "snippet": "", "contacts": []any{}, "unfiled_from": "grace@navy.mil", "unfiled_name": "Grace Hopper"},
		"m4": {"subject": "Gone", "snippet": "x", "contacts": []any{"gone"}, "account_id": "gone"},
	}
	for id, fields := range old {
		fields[mail.Contacts] = fields["contacts"]
		delete(fields, "contacts")
		for name, value := range map[string]any{"type": "email", "thread_id": id + "@mail", "from": "grace@navy.mil", "to": []any{me},
			"at": "2025-12-06T05:46:40Z", "direction": "inbound", "mailbox": me} {
			if fields[name] == nil {
				fields[name] = value
			}
		}
		_, err := f.records.PutRecord(f.ctx, "communications", recordID("gm_", id+"@mail"), fields, "gmail")
		must(t, err)
	}
	was := map[string]records.Record{}
	for _, one := range f.all("communications") {
		was[one.ID] = one
	}
	timeline, err := f.records.GetTimeline(f.ctx, "contacts", "c1", 0)
	must(t, err)

	must(t, tenant.DB.Update(f.ctx, func(tx *sql.Tx) error { return carryEmails(f.ctx, tx) }))
	now := f.mail()
	if len(now) != 4 || len(f.all("communications")) != 0 {
		t.Fatalf("%d emails, %d left behind", len(now), len(f.all("communications")))
	}
	for _, one := range now {
		before := was[one.ID]
		for name, value := range before.Fields {
			after := one.Fields[name]
			switch name {
			case mail.Contacts, "account_id": // checked below
				continue
			case "to":
				value, after = stringList(value), any(stringList(after))
			}
			if !reflect.DeepEqual(after, value) {
				t.Errorf("%s: %s was %v, is %v", before.Fields["subject"], name, value, after)
			}
		}
		if one.Version != before.Version {
			t.Errorf("version %d, was %d", one.Version, before.Version)
		}
	}
	for id, want := range map[string][]string{"m1": {"c2", "", "c2", "c1"}, "m2": {"", "a1"}, "m3": {"", ""}, "m4": {"", ""}} {
		if got := f.task(id); !slices.Equal(on(got), want) || got["completed_at"] != "2025-12-06T05:46:40Z" || got["status"] != "Completed" {
			t.Errorf("%s = %v", id, got)
		}
	}
	after, err := f.records.GetTimeline(f.ctx, "contacts", "c1", 0)
	must(t, err)
	if len(after) != len(timeline) || after[len(after)-1].Entity != mail.Entity {
		t.Errorf("the contact's history has %d entries, had %d", len(after), len(timeline))
	}

	// The same messages read again are not stored again, and what waits still does.
	f.deliver("101", gmailBody("m1", "ada@lovelace.io", me, "Hello", "Hi there"), gmailBody("m3", "grace@navy.mil", me, "Who", ""))
	f.sync()
	if len(f.mail()) != 4 || f.unfiled(tenant).Total != 1 {
		t.Fatalf("%d emails, %d unfiled", len(f.mail()), f.unfiled(tenant).Total)
	}
	f.contact("c3", "grace@navy.mil")
	if got := f.task("m3"); isUnfiled(got) || got["contact_id"] != "c3" {
		t.Fatalf("claimed = %v", got)
	}
}
