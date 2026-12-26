package gsync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestConnectDefaultsAreCautious(t *testing.T) {
	f := newFixture(t)
	f.connect()
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(t, err)
	if len(connections) != 1 || connections[0].Email != me {
		t.Fatalf("connections = %+v", connections)
	}
	got := connections[0]
	if len(got.Sources) != 1 || got.Sources[0].Name != sourceGmail || got.AutoAddEmail || got.StoreBody {
		t.Fatalf("defaults = %+v", got)
	}
	info, err := os.Stat(filepath.Join(f.dataDir, stateFile))
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %v", info.Mode().Perm())
	}
}

func TestConnectNeedsMailAccess(t *testing.T) {
	f := newFixture(t)
	f.google.scope = "openid"
	if _, err := f.syncer.Finish(f.ctx, f.state(), "code"); !errors.Is(err, ErrBadSignIn) {
		t.Fatalf("err = %v", err)
	}
}

func TestSignInLinkWorksOnce(t *testing.T) {
	f := newFixture(t)
	state := f.state()
	_, err := f.syncer.Finish(f.ctx, state, "code")
	must(t, err)
	for _, bad := range []string{state, "made-up", ""} {
		if _, err := f.syncer.Finish(f.ctx, bad, "code"); !errors.Is(err, ErrBadSignIn) {
			t.Fatalf("state %q: err = %v", bad, err)
		}
	}
}

func TestDisconnectForgetsAndRevokes(t *testing.T) {
	f := newFixture(t)
	f.connect()
	must(t, f.syncer.Disconnect(f.ctx, "acme", "Sam@OurCo.com"))
	connections, err := f.syncer.Connections(f.ctx, "acme")
	must(t, err)
	if len(connections) != 0 || f.google.revoked != 1 {
		t.Fatalf("connections = %+v revoked = %d", connections, f.google.revoked)
	}
	if err := f.syncer.Disconnect(f.ctx, "acme", me); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("second disconnect = %v", err)
	}
}
