package version

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// Each line of versions.txt is a number and what changed, counting down to 1.
func TestVersionsList(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(versions, "\n"), "\n")
	for i, line := range lines {
		want := strconv.Itoa(len(lines) - i)
		if got, title, _ := strings.Cut(line, " "); got != want || strings.TrimSpace(title) == "" {
			t.Errorf("line %d is %q, not %s and what changed", i+1, line, want)
		}
	}
	if number != len(lines) {
		t.Errorf("the program says version %d, the list %d", number, len(lines))
	}
}

// The number is told wherever the CRM runs, and a look on GitHub leaves it.
func TestNumberIsTold(t *testing.T) {
	if got := current(Info{}, t.TempDir(), time.Now()).Number; got != number {
		t.Errorf("off Railway: %d", got)
	}
	r := newRailway(Info{}, t.TempDir(), func(name string) string {
		return map[string]string{"RAILWAY_PROJECT_ID": "p1", "QCORE_VERSIONS_URL": "http://127.0.0.1:0"}[name]
	})
	if got := r.current().Number; got != number {
		t.Errorf("on Railway: %d", got)
	}
}
