package gsync

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/fastcrm/qcore/internal/platform"
)

// keeping connects a mailbox that also keeps email matching nobody, with the
// hook the server puts on every tenant.
func keeping(t *testing.T) (*fixture, *platform.Tenant) {
	f := newFixture(t)
	service, engine, err := f.manager.Service(f.ctx, "acme")
	must(t, err)
	service.Use(claims{service})
	f.connectAndStart()
	f.keep(true)
	return f, &platform.Tenant{ID: "acme", Records: service, DB: engine}
}

func (f *fixture) keep(on bool) {
	f.t.Helper()
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{KeepUnmatched: &on})
	must(f.t, err)
}

func (f *fixture) unfiled(t *platform.Tenant) unfiledPage {
	f.t.Helper()
	page, err := listUnfiled(f.ctx, t, "", 1, 100)
	must(f.t, err)
	return page
}

func (f *fixture) subjects() map[string]map[string]any {
	f.t.Helper()
	out := map[string]map[string]any{}
	for _, one := range f.all("communications") {
		out[one.Fields["subject"].(string)] = one.Fields
	}
	return out
}

func TestEmailThatMatchesNobodyIsKeptOnlyWhenChosen(t *testing.T) {
	f, tenant := keeping(t)
	f.keep(false)
	f.deliver("101", gmailBody("m1", "Grace Hopper <grace@navy.mil>", me, "Before", "hi"))
	f.sync()
	if len(f.all("communications")) != 0 {
		t.Fatal("kept without the choice")
	}
	f.keep(true)
	f.contact("c1", "ada@lovelace.io")
	f.deliver("102",
		gmailBody("m2", "Grace Hopper <Grace@navy.mil>", me, "Intro", "hi"),
		gmailBody("m3", me, "pal@gmail.com", "Lunch", "?"),
		gmailBody("m4", "ada@lovelace.io", me, "Known", "yes"),
		// None of these is kept.
		gmailBody("r1", "noreply@shop.example", me+", someone@else.example", "Robot", "x"),
		gmailBody("r2", "Jo <jo@news.example>", me, "Newsletter", "x", "List-Unsubscribe", "<https://news.example/off>"),
		gmailBody("r3", "kim@ourco.com", me, "Among us", "x"),
	)
	f.sync()
	f.sync()
	page := f.unfiled(tenant)
	if page.Total != 2 || len(f.all("communications")) != 3 {
		t.Fatalf("unfiled = %+v, stored = %v", page, f.subjects())
	}
	people := map[string]unfiledEmail{}
	for _, one := range page.Emails {
		people[one.From] = one
	}
	grace := people["grace@navy.mil"]
	if grace.FirstName != "Grace" || grace.LastName != "Hopper" || grace.SamePerson != 1 || grace.Fields["body"] != nil {
		t.Fatalf("grace = %+v", grace)
	}
	if people["pal@gmail.com"].Fields["direction"] != "outbound" {
		t.Fatalf("pal = %+v", people["pal@gmail.com"])
	}
	if len(f.all("contacts")) != 1 || len(f.all("accounts")) != 0 {
		t.Fatal("keeping an email added somebody")
	}
	// Switched off again, what is here stays and no more comes.
	f.keep(false)
	f.deliver("103", gmailBody("m5", "grace@navy.mil", me, "Re: Intro", "hi", "References", "<m2@mail>"))
	f.sync()
	if got := f.unfiled(tenant).Total; got != 2 {
		t.Fatalf("unfiled after switching off = %d", got)
	}
}

func TestSkippedDomainsStayOut(t *testing.T) {
	f, tenant := keeping(t)
	skip := []string{"secret.example"}
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{SkipDomains: &skip})
	must(t, err)
	f.deliver("101",
		gmailBody("m1", "a@secret.example", me+", b@open.example", "From skipped", "x"),
		gmailBody("m2", me, "a@secret.example", "To skipped", "x"))
	f.sync()
	if page := f.unfiled(tenant); page.Total != 0 {
		t.Fatalf("unfiled = %+v", page)
	}
}

func TestAttachingUnfiledEmail(t *testing.T) {
	f, tenant := keeping(t)
	f.deliver("101",
		gmailBody("m1", "grace@navy.mil", me, "One", "1"), gmailBody("m2", "grace@navy.mil", me, "Two", "2"),
		gmailBody("m3", "grace@navy.mil", me, "Three", "3"), gmailBody("m4", "joe@else.example", me, "Other", "4"))
	f.sync()
	_, err := f.records.PutRecord(f.ctx, "accounts", "a1", map[string]any{"name": "Navy"}, "test")
	must(t, err)
	_, err = f.records.PutRecord(f.ctx, "contacts", "c1", map[string]any{"last_name": "H", "email": "g@home.example", "account_id": "a1"}, "test")
	must(t, err)

	first := recordID("gm_", "m1@mail")
	count, err := attach(f.ctx, tenant, first, attachment{ContactID: "c1"})
	must(t, err)
	if got := f.subjects(); count != 1 || got["One"]["account_id"] != "a1" || isUnfiled(got["One"]) || !isUnfiled(got["Two"]) {
		t.Fatalf("count = %d mail = %v", count, got)
	}
	count, err = attach(f.ctx, tenant, recordID("gm_", "m2@mail"), attachment{AccountID: "a1", SamePerson: true})
	must(t, err)
	if page := f.unfiled(tenant); count != 2 || page.Total != 1 || page.Emails[0].From != "joe@else.example" {
		t.Fatalf("count = %d unfiled = %+v", count, page)
	}
	// A reply follows its conversation, though the address is on nobody.
	f.deliver("102", gmailBody("m5", "grace@navy.mil", me, "Re: One", "5", "References", "<m1@mail>"))
	f.sync()
	if got := f.subjects()["Re: One"]; isUnfiled(got) || stringList(got["resolved_contact_ids"])[0] != "c1" {
		t.Fatalf("reply = %v", got)
	}
	for _, wrong := range []struct {
		id     string
		to     attachment
		status int
	}{
		{first, attachment{}, 400}, {first, attachment{ContactID: "nope"}, 400},
		{first, attachment{AccountID: "nope"}, 400}, {"nope", attachment{ContactID: "c1"}, 404},
	} {
		_, err := attach(f.ctx, tenant, wrong.id, wrong.to)
		var refused *platform.Error
		if !errors.As(err, &refused) || refused.Status != wrong.status {
			t.Fatalf("%+v: %v", wrong, err)
		}
	}
}

func TestAContactWithTheAddressTakesItsUnfiledEmail(t *testing.T) {
	f, tenant := keeping(t)
	f.deliver("101", gmailBody("m1", "grace@navy.mil", me, "One", "1"), gmailBody("m2", "joe@else.example", me, "Two", "2"))
	f.sync()
	f.contact("c1", "Grace@Navy.mil")
	f.contact("c2", "nobody@else.example")
	if page := f.unfiled(tenant); page.Total != 1 || page.Emails[0].From != "joe@else.example" {
		t.Fatalf("unfiled = %+v", page)
	}
	f.contact("c2", "joe@else.example") // the address is corrected later
	if page := f.unfiled(tenant); page.Total != 0 {
		t.Fatalf("unfiled = %+v", page)
	}
	// Added by the sync after a reply, the person takes what came before it.
	on := true
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{AutoAddEmail: &on})
	must(t, err)
	f.deliver("102", gmailBody("m3", "Al <al@bell.example>", me, "Three", "3"),
		gmailBody("m4", me, "al@bell.example", "Re: Three", "4", "References", "<m3@mail>"))
	f.sync()
	if got := f.subjects(); f.unfiled(tenant).Total != 0 || got["Three"]["account_id"] == nil {
		t.Fatalf("mail = %v", got)
	}
}

func TestErasingUnfiledEmailLeavesNothing(t *testing.T) {
	f, tenant := keeping(t)
	f.contact("c1", "ada@lovelace.io")
	f.deliver("101", gmailBody("m1", "ada@lovelace.io", me, "Filed", "1"),
		gmailBody("m2", "grace@navy.mil", me, "Quokka one", "2"), gmailBody("m3", "joe@else.example", me, "Quokka two", "3"))
	f.sync()
	if _, err := eraseUnfiled(f.ctx, tenant, recordID("gm_", "m1@mail")); err == nil {
		t.Fatal("a filed email was erased")
	}
	count, err := eraseUnfiled(f.ctx, tenant, recordID("gm_", "m2@mail"))
	must(t, err)
	if count != 1 || f.unfiled(tenant).Total != 1 {
		t.Fatalf("count = %d", count)
	}
	_, err = eraseUnfiled(f.ctx, tenant, "")
	must(t, err)
	left := 0
	must(t, tenant.DB.View(f.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT (SELECT COUNT(*) FROM events WHERE fields LIKE '%Quokka%') +
			(SELECT COUNT(*) FROM timeline_refs WHERE id LIKE '%Quokka%')`).Scan(&left)
	}))
	if left != 0 || len(f.all("communications")) != 1 {
		t.Fatalf("left behind = %d", left)
	}
	f.contact("c3", "new@row.example") // the history still takes writes
}

func TestOlderAndCaughtUpEmailFollowTheChoice(t *testing.T) {
	f, tenant := keeping(t)
	grace := gmailBody("m1", "grace@navy.mil", me, "Older", "1")
	robot := gmailBody("m2", "noreply@navy.mil", me, "Robot", "2")
	size := ""
	list := map[string]any{"messages": []any{map[string]any{"id": "m2"}, map[string]any{"id": "m1"}}}
	f.google.set("/gmail/v1/users/me/messages/m1", grace)
	f.google.set("/gmail/v1/users/me/messages/m2", robot)
	f.google.set("/gmail/v1/users/me/messages", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size = r.URL.Query().Get("maxResults")
		json.NewEncoder(w).Encode(list)
	}))
	older := func() Older {
		t.Helper()
		_, err := f.syncer.BringOlder(f.ctx, "acme", me, 0)
		must(t, err)
		return *f.sync()[0].Older
	}
	f.keep(false)
	if run := older(); run.Seen != 2 || run.Filed != 0 || size != "120" {
		t.Fatalf("known only: %+v, a page of %s", run, size)
	}
	f.keep(true)
	if run := older(); run.Seen != 2 || run.Filed != 1 || size != "50" || f.unfiled(tenant).Total != 1 {
		t.Fatalf("everybody: %+v, a page of %s", run, size)
	}
	// Read again once their company is known, it is filed there.
	_, err := f.records.PutRecord(f.ctx, "accounts", "a1", map[string]any{"name": "Navy", "domain": "navy.mil"}, "test")
	must(t, err)
	older()
	if got := f.subjects()["Older"]; isUnfiled(got) || got["account_id"] != "a1" {
		t.Fatalf("read again = %v", got)
	}

	// After a stop so long that Google forgot the place.
	f.google.set("/gmail/v1/users/me/history", http.StatusNotFound)
	f.google.set("/gmail/v1/users/me/messages/m3", gmailBody("m3", "joe@else.example", me, "Missed", "3"))
	list["messages"] = []any{map[string]any{"id": "m3"}}
	f.sync()
	if page := f.unfiled(tenant); page.Total != 1 || page.Emails[0].Fields["subject"] != "Missed" {
		t.Fatalf("caught up = %+v", page)
	}
}

func TestSearchingUnfiledEmail(t *testing.T) {
	f, tenant := keeping(t)
	f.deliver("101", gmailBody("m1", "Grace Hopper <grace@navy.mil>", me, "Intro", "ships"), gmailBody("m2", "joe@else.example", me, "100% off", "x"))
	f.sync()
	for search, want := range map[string]int{"hopper": 1, "NAVY": 1, "ships": 1, "100%": 1, "%": 1, "zebra": 0} {
		page, err := listUnfiled(f.ctx, tenant, search, 1, 1)
		must(t, err)
		if page.Total != want {
			t.Fatalf("%q found %d", search, page.Total)
		}
	}
}

// A file made before the choice was there opens with it off.
func TestAnOlderFileStartsWithTodaysChoice(t *testing.T) {
	f := newFixture(t)
	f.connect()
	_, err := f.syncer.state.db.Exec(`ALTER TABLE connections DROP COLUMN keep_unmatched`)
	must(t, err)
	must(t, f.syncer.Close())
	state, err := openState(f.dataDir)
	must(t, err)
	defer state.db.Close()
	connections, err := state.connections(f.ctx, "acme")
	must(t, err)
	if len(connections) != 1 || connections[0].KeepUnmatched {
		t.Fatalf("connections = %+v", connections)
	}
}
