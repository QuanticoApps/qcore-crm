package version

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestUpdateByItselfOnRailway(t *testing.T) {
	fake := &standIn{kind: "Authorization"}
	server := httptest.NewServer(fake)
	defer server.Close()
	r := start(t, server.URL, t.TempDir(), "tree1", "d1")
	now := time.Now()
	r.checkNow(now)
	r.updateByItself(now)
	if len(fake.deployed) != 0 {
		t.Fatal("updated itself with the switch off")
	}
	if err := setAuto(r.dataDir, true); err != nil {
		t.Fatal(err)
	}
	r.updateByItself(now)
	r.updateByItself(now)
	if len(fake.deployed) != 1 || r.current().Asked != AskUpdate {
		t.Fatalf("with the switch on asked for %v", fake.deployed)
	}
	r.step(r.last, "FAILED", nil, now)
	r.updateByItself(now)
	if len(fake.deployed) != 1 {
		t.Fatal("a version that failed was tried again by itself")
	}
	if err := r.update(now); err != nil || len(fake.deployed) != 2 {
		t.Fatalf("a press does not try it again: %v", err)
	}
}

// A look that failed says nothing sure, so nothing is asked for on it.
func TestNotByItselfAfterAFailedLook(t *testing.T) {
	dir := t.TempDir()
	if err := setAuto(dir, true); err != nil {
		t.Fatal(err)
	}
	failed := time.Now()
	status := Status{Newer: &Info{ID: "bbb"}, LookFailed: &failed}
	if err := askByItself(dir, status); err != nil || Wanted(dir) != "" {
		t.Fatalf("asked for %q, %v", Wanted(dir), err)
	}
	status.LookFailed = nil
	if err := askByItself(dir, status); err != nil || Wanted(dir) != AskUpdate {
		t.Fatalf("asked for %q, %v", Wanted(dir), err)
	}
}
