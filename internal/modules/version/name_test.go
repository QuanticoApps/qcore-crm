package version

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A newer version is told by the number and title in its own list, and never by
// the title of a merge.
func TestNewerIsNamedByNumber(t *testing.T) {
	entry := func(sha, message string, parents ...string) string {
		for i, p := range parents {
			parents[i] = fmt.Sprintf(`{"sha":%q}`, p)
		}
		return fmt.Sprintf(`{"sha":%q,"parents":[%s],"commit":{"message":%q,"tree":{"sha":"tree-%s"}}}`, sha, strings.Join(parents, ","), message, sha)
	}
	list := "[" + entry("new", "Merge pull request #2 from x/y", "old", "work") + "," + entry("work", "Plain words", "old") + "," +
		entry("old", "Merge pull request #1 from x/z", "a", "b") + "]"
	file, reads := "", 0
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/list":
			fmt.Fprint(w, list)
		case "/file/new":
			reads++
			if file == "" {
				http.Error(w, "gone", http.StatusNotFound)
				return
			}
			fmt.Fprint(w, file)
		}
	}))
	defer github.Close()
	r := newRailway(Info{}, t.TempDir(), func(name string) string {
		return map[string]string{"RAILWAY_PROJECT_ID": "p1", "QCORE_VERSIONS_URL": github.URL + "/list",
			"QCORE_VERSION_FILE_URL": github.URL + "/file/{sha}"}[name]
	})
	r.tree = "tree-old"
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	newer := func() string {
		if err := r.look(now); err != nil {
			t.Fatal(err)
		}
		return r.current().Newer.Title
	}
	for _, unread := range []string{"", "no number here\n"} {
		file = unread
		if got := newer(); got != "Plain words" {
			t.Errorf("with the list %q: %q", unread, got)
		}
	}
	// A change that raised no number changed nothing in the program.
	file = fmt.Sprintf("%d Same number\n", number)
	if err := r.look(now); err != nil {
		t.Fatal(err)
	}
	if got := r.current(); got.Newer != nil || !got.Sure {
		t.Errorf("with the same number: %+v", got.Newer)
	}
	r.top = top{} // forget what was read, as for another change
	file = fmt.Sprintf("%d Do a new thing\n%d Older\n", number+1, number)
	want := fmt.Sprintf("Version %d: Do a new thing", number+1)
	if got := newer(); got != want {
		t.Errorf("newer is %q, not %q", got, want)
	}
	before := reads
	if got := newer(); got != want || reads != before {
		t.Errorf("a name once read is not kept: %q, read %d more times", got, reads-before)
	}
	// What runs here is a merge, so it is named from this program's own list.
	if got := r.current().Title; got != title {
		t.Errorf("this one is %q, not %q", got, title)
	}
}

// An update asked for by an older program, which noted a merge's title, is told
// by the number of what it brought.
func TestUpdatedToNamesAMergeByNumber(t *testing.T) {
	r := newRailway(Info{}, t.TempDir(), func(name string) string {
		return map[string]string{"RAILWAY_PROJECT_ID": "p1", "RAILWAY_DEPLOYMENT_ID": "d2"}[name]
	})
	r.settle = 0
	r.last = deployed{SHA: "2222222222", ID: "d2", Title: "Merge pull request #2 from x/y"}
	r.resume()
	want := fmt.Sprintf("Updated to: Version %d: %s", number, title)
	if got := r.current().Result; got == nil || got.Message != want {
		t.Errorf("told %+v, not %q", got, want)
	}
}
