package version

import (
	"strings"
	"testing"
	"time"
)

func TestReportAndRequest(t *testing.T) {
	dir := t.TempDir()
	running := Info{ID: "aaa", Title: "Old"}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	if got := current(running, dir, now); got.Checker || got.Newer != nil || got.Asked != "" {
		t.Fatalf("before any report: %+v", got)
	}
	report := func(lines string, at time.Time) {
		t.Helper()
		if err := Report(dir, strings.NewReader(lines), at); err != nil {
			t.Fatal(err)
		}
	}
	report("looked=yes\nnewer_id=bbb\nnewer_date=2026-01-02T00:00:00Z\nnewer_title=It's \"new\" = better\n", now)
	got := current(running, dir, now.Add(time.Minute))
	if !got.Checker || got.Newer == nil || got.Newer.Title != `It's "new" = better` || got.Looked == nil {
		t.Fatalf("after a look: %+v", got)
	}
	if current(running, dir, now.Add(checkerQuiet+time.Second)).Checker {
		t.Fatal("a checker unheard for a while still counts as running")
	}

	if err := ask(dir, AskUpdate); err != nil {
		t.Fatal(err)
	}
	if Wanted(dir) != AskUpdate {
		t.Fatalf("wanted %q", Wanted(dir))
	}
	// A plain tick keeps what was found and what was asked.
	report("", now.Add(time.Minute))
	if got := current(running, dir, now.Add(time.Minute)); got.Newer == nil || got.Asked != AskUpdate {
		t.Fatalf("a tick lost something: %+v", got)
	}
	report("result=failed\nmessage=Not updated: it did not build.\ndone=yes\n", now.Add(2*time.Minute))
	got = current(running, dir, now.Add(2*time.Minute))
	if got.Asked != "" || got.Result == nil || got.Result.OK || got.Result.Message != "Not updated: it did not build." {
		t.Fatalf("after a failed update: %+v", got)
	}
	// Once the newer version is the one running, it is no longer offered.
	if got := current(Info{ID: "bbb"}, dir, now.Add(2*time.Minute)); got.Newer != nil {
		t.Fatalf("offers the version it runs: %+v", got)
	}
	// A version brought in by hand stops being offered at the next tick, without a new look.
	report("looked=yes\nnewer_id=ccc\n", now.Add(3*time.Minute))
	looked := *current(running, dir, now.Add(3*time.Minute)).Looked
	report("newer=known\n", now.Add(4*time.Minute))
	if got := current(running, dir, now.Add(4*time.Minute)); got.Newer != nil || !got.Looked.Equal(looked) {
		t.Fatalf("a tick that knows nothing is waiting: %+v", got)
	}
	report("looked=yes\n", now.Add(3*time.Minute))
	if got := current(running, dir, now.Add(3*time.Minute)); got.Newer != nil {
		t.Fatalf("a look that found nothing kept the old find: %+v", got)
	}
}

// The newest version may be claimed only after a recent look that worked.
func TestSure(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	steps := []struct {
		name, lines string
		after       time.Duration
		sure        bool
		failed      bool
		newer       bool
	}{
		{"a checker that has not looked", "newer=known\n", 0, false, false, false},
		{"a first look that fails", "look=failed\n", time.Minute, false, true, false},
		{"a look that works", "looked=yes\n", 2 * time.Minute, true, false, false},
		{"a tick without a look", "newer=known\n", 3 * time.Minute, true, false, false},
		{"a look that fails", "look=failed\nnewer=known\n", 4 * time.Minute, false, true, false},
		{"a tick after it", "newer=known\n", 5 * time.Minute, false, true, false},
		{"a look that finds one", "looked=yes\nnewer_id=bbb\n", 6 * time.Minute, true, false, true},
		{"a failed look keeps the find", "look=failed\nnewer=known\nnewer_id=bbb\n", 7 * time.Minute, false, true, true},
		{"a look that works again", "looked=yes\n", 8 * time.Minute, true, false, false},
		{"a copy with changes of its own", "looked=yes\nnewer=known\nlatest_id=ccc\n", 8*time.Minute + time.Second, false, false, false},
		{"those changes gone", "newer=known\n", 8*time.Minute + 2*time.Second, true, false, false},
		{"ticks without a look for an hour", "newer=known\n", 8*time.Minute + time.Second + lookFresh, false, false, false},
	}
	for _, step := range steps {
		now := start.Add(step.after)
		if err := Report(dir, strings.NewReader(step.lines), now); err != nil {
			t.Fatal(err)
		}
		got := current(Info{ID: "aaa"}, dir, now)
		if got.Sure != step.sure || (got.LookFailed != nil) != step.failed || (got.Newer != nil) != step.newer {
			t.Errorf("%s: %+v", step.name, got)
		}
	}
	if err := Report(dir, strings.NewReader("looked=yes\n"), start); err != nil {
		t.Fatal(err)
	}
	if current(Info{ID: "aaa"}, dir, start.Add(checkerQuiet)).Sure {
		t.Error("sure with the checker stopped")
	}
}
