package gsync

import (
	"errors"
	"testing"
)

// A server with no Google app of its own takes one from the tenant.
func TestKeysTypedIn(t *testing.T) {
	f := newFixture(t)
	f.syncer.config.ClientID, f.syncer.config.ClientSecret = "", ""
	if _, err := f.syncer.ConnectURL(f.ctx, "acme"); !errors.Is(err, ErrNoKeys) {
		t.Fatalf("connect without keys: %v", err)
	}
	for _, bad := range [][2]string{{"", "s"}, {"id", ""}, {"i d", "s"}} {
		if err := f.syncer.SetKeys(f.ctx, "acme", bad[0], bad[1]); !errors.Is(err, ErrBadKeys) {
			t.Fatalf("keys %q: err = %v", bad, err)
		}
	}
	must(t, f.syncer.SetKeys(f.ctx, "acme", " typed-id\n", " typed-secret "))
	from, id, err := f.syncer.Keys(f.ctx, "acme")
	must(t, err)
	if from != "screen" || id != "typed-id" {
		t.Fatalf("keys = %q %q", from, id)
	}
	f.connect()
	if f.google.client != "typed-id/typed-secret" {
		t.Fatalf("google saw %q", f.google.client)
	}
	// Another tenant has no keys of its own.
	if from, _, _ := f.syncer.Keys(f.ctx, "other"); from != "" {
		t.Fatalf("other tenant keys = %q", from)
	}
}

func TestServerKeysWin(t *testing.T) {
	f := newFixture(t)
	if err := f.syncer.SetKeys(f.ctx, "acme", "typed-id", "typed-secret"); !errors.Is(err, ErrBadKeys) {
		t.Fatalf("err = %v", err)
	}
	from, id, err := f.syncer.Keys(f.ctx, "acme")
	must(t, err)
	if from != "file" || id != "id" {
		t.Fatalf("keys = %q %q", from, id)
	}
}
