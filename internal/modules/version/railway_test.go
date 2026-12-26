package version

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOnlyOnRailway(t *testing.T) {
	if newRailway(Info{}, func(string) string { return "" }) != nil {
		t.Fatal("looks by itself off Railway")
	}
}

func TestRailwayLook(t *testing.T) {
	entry := func(sha, tree, title string) string {
		return fmt.Sprintf(`{"sha":%q,"commit":{"message":%q,"committer":{"date":"2026-01-02T03:04:05Z"},"tree":{"sha":%q}}}`, sha, title+"\n\nmore", tree)
	}
	up := true
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			http.Error(w, "rate limited", http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, "[%s,%s]", entry("2222222222", "tree2", "Second"), entry("1111111111", "tree1", "First"))
	}))
	defer github.Close()

	tests := []struct {
		name, sha, tree string
		before, runs    string // the title shown before and after a look
		newer, latest   string
		sure            bool
	}{
		{"named by Railway, newest", "2222222222", "", "Told", "Second", "", "", true},
		{"named by Railway, older", "1111111111", "", "Told", "First", "Second", "", false},
		{"known by its files, newest", "", "tree2", "", "Second", "", "", true},
		{"known by its files, older", "", "tree1", "", "First", "Second", "", false},
		{"an own copy holding the same files", "9999999999", "tree1", "Told", "First", "Second", "", false},
		{"an own copy with changes", "9999999999", "tree9", "Told", "Told", "", "Second", false},
		{"nothing known", "", "", "", "", "", "Second", false},
	}
	title := func(info *Info) string {
		if info == nil {
			return ""
		}
		return info.Title
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, test := range tests {
		env := map[string]string{"RAILWAY_PROJECT_ID": "p1", "RAILWAY_GIT_COMMIT_SHA": test.sha, "RAILWAY_GIT_COMMIT_MESSAGE": "Told\n\nmore"}
		r := newRailway(Info{}, func(name string) string { return env[name] })
		r.url, r.tree = github.URL, test.tree
		if got := r.current(); got.Title != test.before || !got.Railway || got.Sure || got.Checker {
			t.Errorf("%s, before a look: %+v", test.name, got)
		}
		up = false
		if err := r.look(now); err == nil {
			t.Errorf("%s: a refusal is not an error", test.name)
		}
		if got := r.current(); got.LookFailed == nil || got.Looked != nil || got.Sure || got.Title != test.before {
			t.Errorf("%s, a first look that failed: %+v", test.name, got)
		}
		up = true
		if err := r.look(now); err != nil {
			t.Fatal(err)
		}
		got := r.current()
		if got.Title != test.runs || title(got.Newer) != test.newer || title(got.Latest) != test.latest ||
			got.Sure != test.sure || got.Looked == nil || got.LookFailed != nil {
			t.Errorf("%s: %+v", test.name, got)
		}
		up = false
		r.look(now.Add(lookEvery))
		got = r.current()
		if got.Title != test.runs || title(got.Newer) != test.newer || got.Sure || got.LookFailed == nil || !got.Looked.Equal(now) {
			t.Errorf("%s, then a look that failed: %+v", test.name, got)
		}
	}
}
