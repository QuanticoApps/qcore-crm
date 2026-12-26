package gsync

import (
	"net/http"
	"strings"
	"testing"
)

const messages = "/gmail/v1/users/me/messages"

func ids(list ...string) []map[string]string {
	out := []map[string]string{}
	for _, id := range list {
		out = append(out, map[string]string{"id": id})
	}
	return out
}

// older puts three old emails in the mailbox, over two pages: two from a
// known contact, one sent to a stranger.
func (f *fixture) older() {
	f.contact("c1", "ada@lovelace.io")
	f.connect()
	for _, m := range []map[string]any{
		gmailBody("o0", "ada@lovelace.io", me, "Oldest", "first"),
		gmailBody("o1", "ada@lovelace.io", me, "Older", "second"),
		gmailBody("o2", me, "stranger@nowhere.io", "To a stranger", "third"),
	} {
		f.google.set(messages+"/"+m["id"].(string), m)
	}
	f.google.set(messages, map[string]any{"messages": ids("o2", "o1"), "nextPageToken": "p2"})
	f.google.set(messages+"?pageToken=p2", map[string]any{"messages": ids("o0")})
}

func (f *fixture) olderNow() Older {
	f.t.Helper()
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(f.t, err)
	if connections[0].Older == nil {
		f.t.Fatal("no older email request")
	}
	return *connections[0].Older
}

func TestOlderEmailComesInByPages(t *testing.T) {
	f := newFixture(t)
	f.older()
	on := true
	_, err := f.syncer.Configure(f.ctx, "acme", me, Settings{AutoAddEmail: &on})
	must(t, err)
	if len(f.all("communications")) != 0 {
		t.Fatal("older email came in unasked")
	}
	_, err = f.syncer.BringOlder(f.ctx, "acme", me, 30)
	must(t, err)

	must(t, f.syncer.RunDue(f.ctx, "acme"))
	if got := f.olderNow(); got.Seen != 2 || got.Filed != 1 || got.State != olderRunning || got.Since == nil {
		t.Fatalf("after page one = %+v", got)
	}
	if !strings.HasPrefix(f.google.search, "after:") {
		t.Fatalf("search = %q", f.google.search)
	}
	must(t, f.syncer.RunDue(f.ctx, "acme")) // the next page is not due for a minute
	if got := f.olderNow(); got.Seen != 2 {
		t.Fatalf("ran again before it was due: %+v", got)
	}
	f.sync() // Check now does not wait
	if got := f.olderNow(); got.Seen != 3 || got.Filed != 2 || got.State != olderDone || got.EndedAt == nil {
		t.Fatalf("at the end = %+v", got)
	}
	// Known people only: the stranger written to is not added.
	if len(f.all("communications")) != 2 || len(f.all("contacts")) != 1 {
		t.Fatalf("communications = %d contacts = %d", len(f.all("communications")), len(f.all("contacts")))
	}

	// Asking again, for all of it, files nothing twice.
	_, err = f.syncer.BringOlder(f.ctx, "acme", me, 0)
	must(t, err)
	f.sync()
	f.sync()
	if got := f.olderNow(); got.Seen != 3 || got.Filed != 0 || got.State != olderDone || got.Since != nil || f.google.search != "" {
		t.Fatalf("second run = %+v search %q", got, f.google.search)
	}
	if len(f.all("communications")) != 2 {
		t.Fatalf("communications = %d", len(f.all("communications")))
	}
}

func TestOlderEmailWaitsWhenGoogleSaysSlowDown(t *testing.T) {
	f := newFixture(t)
	f.older()
	_, err := f.syncer.BringOlder(f.ctx, "acme", me, 90)
	must(t, err)
	f.google.set(messages+"/o1", http.StatusTooManyRequests)
	f.sync()
	if got := f.olderNow(); got.Seen != 0 || got.State != olderRunning || got.Error != "google asked to slow down" {
		t.Fatalf("slowed = %+v", got)
	}
	f.google.set(messages+"/o1", gmailBody("o1", "ada@lovelace.io", me, "Older", "second"))
	f.sync()
	f.sync()
	if got := f.olderNow(); got.Seen != 3 || got.Filed != 2 || got.Error != "" || len(f.all("communications")) != 2 {
		t.Fatalf("after the wait = %+v", got)
	}
}

func TestOlderEmailStops(t *testing.T) {
	f := newFixture(t)
	f.older()
	if _, err := f.syncer.BringOlder(f.ctx, "acme", me, -1); err == nil {
		t.Fatal("took a negative number of days")
	}
	_, err := f.syncer.BringOlder(f.ctx, "acme", me, 365)
	must(t, err)
	f.sync()
	_, err = f.syncer.StopOlder(f.ctx, "acme", me)
	must(t, err)
	f.sync()
	if got := f.olderNow(); got.Seen != 2 || got.State != olderStopped {
		t.Fatalf("stopped = %+v", got)
	}
	must(t, f.syncer.Disconnect(f.ctx, "acme", me))
	f.connect()
	if connections, _ := f.syncer.Connections(f.ctx, "acme"); connections[0].Older != nil {
		t.Fatal("a reconnected mailbox kept its old request")
	}
}
