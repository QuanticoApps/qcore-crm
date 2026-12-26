package gsync

import (
	"strings"
	"testing"
	"time"
)

// due makes the mailbox's sign-in run out, so the next check must renew it.
func (f *fixture) due() {
	f.t.Helper()
	must(f.t, f.syncer.state.saveAccessToken(f.ctx, "acme", me, "at", time.Now().Add(-time.Minute)))
}

func (f *fixture) mailbox() Connection {
	f.t.Helper()
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(f.t, err)
	return connections[0]
}

func TestARelayMailboxKeepsRenewingThroughTheRelay(t *testing.T) {
	f, relay := relayFixture(t)
	_, err := f.syncer.Finish(f.ctx, f.begin(relay), "sealed-code")
	must(t, err)
	f.sync()

	// Own keys are saved afterwards: new sign-ins use them, this mailbox does not.
	must(t, f.syncer.SetKeys(f.ctx, "acme", "typed-id", "typed-secret"))
	f.due()
	got := f.sync()[0]
	if relay.refreshes != 1 || f.google.client != "" || got.NeedsReconnect || got.Reconnect != "" || got.Sources[0].LastError != "" {
		t.Fatalf("renewals through the relay = %d, google asked directly as %q, mailbox = %+v", relay.refreshes, f.google.client, got)
	}

	// The relay address is taken away: the mailbox says so at once, in plain
	// words, and nobody is asked to renew it.
	f.syncer.config.Relay = ""
	if got := f.mailbox(); !strings.Contains(got.Reconnect, "shared sign-in") || !strings.Contains(got.Reconnect, "Connect it again") {
		t.Fatalf("relay unset = %+v", got)
	}
	f.due()
	got = f.sync()[0]
	if relay.refreshes != 1 || f.google.client != "" || got.Reconnect == "" || got.Sources[0].LastError != got.Reconnect || got.NeedsReconnect {
		t.Fatalf("relay unset, after a check: renewals = %d, google asked as %q, mailbox = %+v", relay.refreshes, f.google.client, got)
	}
	// The address comes back: the mailbox carries on with no reconnect.
	f.syncer.config.Relay = relay.server.URL
	if got := f.sync()[0]; relay.refreshes != 2 || got.Reconnect != "" || got.Sources[0].LastError != "" {
		t.Fatalf("relay back: renewals = %d, mailbox = %+v", relay.refreshes, got)
	}

	// Connecting again with the keys moves the mailbox to them.
	f.connect()
	f.due()
	if got := f.sync()[0]; relay.refreshes != 2 || f.google.client != "typed-id/typed-secret" || got.Sources[0].LastError != "" {
		t.Fatalf("reconnected with keys: renewals through the relay = %d, google asked as %q, mailbox = %+v", relay.refreshes, f.google.client, got)
	}
}

func TestAKeysMailboxKeepsRenewingWithItsKeys(t *testing.T) {
	f, relay := relayFixture(t)
	must(t, f.syncer.SetKeys(f.ctx, "acme", "typed-id", "typed-secret"))
	f.connect()
	f.sync()
	f.due()
	if got := f.sync()[0]; f.google.client != "typed-id/typed-secret" || len(relay.saw) != 0 || got.Sources[0].LastError != "" {
		t.Fatalf("google asked as %q, relay saw %v, mailbox = %+v", f.google.client, relay.saw, got)
	}

	// The keys are removed: the relay is there, but it cannot renew this one.
	must(t, f.syncer.ForgetKeys(f.ctx, "acme"))
	if got := f.mailbox(); !strings.Contains(got.Reconnect, "keys have been removed") || !strings.Contains(got.Reconnect, "Connect it again") {
		t.Fatalf("keys removed = %+v", got)
	}
	f.due()
	if got := f.sync()[0]; len(relay.saw) != 0 || got.Sources[0].LastError != got.Reconnect || got.NeedsReconnect {
		t.Fatalf("keys removed, after a check: relay saw %v, mailbox = %+v", relay.saw, got)
	}
	// The same keys saved again: it carries on.
	must(t, f.syncer.SetKeys(f.ctx, "acme", "typed-id", "typed-secret"))
	if got := f.sync()[0]; got.Reconnect != "" || got.Sources[0].LastError != "" {
		t.Fatalf("keys back = %+v", got)
	}
}

// The stand-in refuses what Google refuses: a renewal under another app.
func TestAnotherAppCannotRenew(t *testing.T) {
	f := newFixture(t)
	f.connect()
	f.sync()
	f.syncer.config.ClientID = "another-id"
	f.due()
	if got := f.sync()[0]; !got.NeedsReconnect {
		t.Fatalf("renewed under another app = %+v", got)
	}
}
