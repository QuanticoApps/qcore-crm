package version

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testToken = "secret-token-1"

// standIn is GitHub's list and Railway's API. kind is the header it takes the
// token in; status is what it says of a deploy, and refuse why it starts none.
type standIn struct {
	kind, status, refuse string
	deployed             []string
}

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		fmt.Fprint(w, `[{"sha":"2222222222","commit":{"message":"Second","tree":{"sha":"tree2"}}},{"sha":"1111111111","commit":{"message":"First","tree":{"sha":"tree1"}}}]`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var in struct {
		Query     string
		Variables map[string]string
	}
	_ = json.Unmarshal(raw, &in)
	say := func(message string) { fmt.Fprintf(w, `{"errors":[{"message":%q}],"data":null}`, message) }
	switch {
	case strings.TrimPrefix(r.Header.Get(s.kind), "Bearer ") != testToken:
		say("Not Authorized")
	case strings.Contains(in.Query, "projectToken"):
		if s.kind != "Project-Access-Token" {
			say("Project Token not found")
			return
		}
		fmt.Fprint(w, `{"data":{"projectToken":{"projectId":"p1","environmentId":"e1"}}}`)
	case strings.Contains(in.Query, "serviceInstanceDeployV2"):
		if s.refuse != "" {
			say(s.refuse)
			return
		}
		s.deployed = append(s.deployed, in.Variables["service"]+" "+in.Variables["environment"]+" "+in.Variables["sha"])
		fmt.Fprint(w, `{"data":{"serviceInstanceDeployV2":"d2"}}`)
	case strings.Contains(in.Query, "serviceInstance("):
		fmt.Fprint(w, `{"data":{"serviceInstance":{"id":"i1"}}}`)
	default:
		fmt.Fprintf(w, `{"data":{"deployment":{"status":%q}}}`, s.status)
	}
}

// start is a server on Railway built from the given files.
func start(t *testing.T, url, dir, tree, deployment string) *railway {
	t.Helper()
	env := map[string]string{"RAILWAY_PROJECT_ID": "p1", "RAILWAY_SERVICE_ID": "s1", "RAILWAY_ENVIRONMENT_ID": "e1",
		"RAILWAY_DEPLOYMENT_ID": deployment, "QCORE_VERSIONS_URL": url, "QCORE_RAILWAY_API": url, "QCORE_RAILWAY_TOKEN": testToken}
	r := newRailway(Info{}, dir, func(name string) string { return env[name] })
	r.tree, r.followEvery, r.settle = tree, time.Hour, 0
	return r
}

func TestUpdateOnRailway(t *testing.T) {
	for _, kind := range []string{"Project-Access-Token", "Authorization"} {
		fake := &standIn{kind: kind}
		server := httptest.NewServer(fake)
		dir := t.TempDir()
		older := start(t, server.URL, dir, "tree1", "d1")
		if err := older.update(time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := older.current(); got.Asked != AskUpdate || !got.CanUpdate {
			t.Fatalf("%s: after a press: %+v", kind, got)
		}
		if err := older.update(time.Now()); err != nil || len(fake.deployed) != 1 || fake.deployed[0] != "s1 e1 2222222222" {
			t.Fatalf("%s: asked for %v, %v", kind, fake.deployed, err)
		}
		// The newer server starts on the same data.
		newer := start(t, server.URL, dir, "tree2", "d2")
		if got := newer.current(); got.Asked != AskUpdate || got.Result != nil {
			t.Fatalf("%s: done before it has stayed up: %+v", kind, got)
		}
		newer.resume()
		if got := newer.current(); got.Asked != "" || !got.Result.ok() || got.Result.Message != "Updated to: Second" {
			t.Fatalf("%s: in the newer server: %+v", kind, got)
		}
		if err := newer.update(time.Now()); err == nil {
			t.Fatalf("%s: updated the newest version", kind)
		}
		saved, _ := os.ReadFile(filepath.Join(folder(dir), "railway.json"))
		if strings.Contains(string(saved), testToken) {
			t.Fatal("the token is in the data folder")
		}
		server.Close()
	}
}

func TestUpdateRefusedOnRailway(t *testing.T) {
	fake := &standIn{kind: "Authorization", refuse: "No commit found for " + testToken}
	server := httptest.NewServer(fake)
	defer server.Close()
	r := start(t, server.URL, t.TempDir(), "tree1", "d1")
	if err := r.update(time.Now()); err != nil {
		t.Fatal(err)
	}
	got := r.current()
	if got.Asked != "" || got.Result == nil || got.Result.OK || !strings.Contains(got.Result.Message, "No commit found") || strings.Contains(got.Result.Message, testToken) {
		t.Fatalf("after a refusal: %+v %+v", got, got.Result)
	}
	// Railway away: nothing is claimed either way.
	server.Close()
	r.update(time.Now())
	if got := r.current(); got.Result.OK || !strings.Contains(got.Result.Message, "may or may not") {
		t.Fatalf("with Railway away: %+v", got.Result)
	}
}

func TestHowADeployEnds(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		status string
		err    error
		after  time.Duration // since it was asked for
		live   time.Duration // since Railway said it runs; 0 is never
		more   bool
	}{
		{"BUILDING", nil, time.Minute, 0, true},
		{"", errors.New("away"), time.Minute, 0, true},
		{"FAILED", nil, time.Minute, 0, false},
		{"CRASHED", nil, time.Minute, 0, false},
		{"REMOVED", nil, time.Minute, 0, false},
		{"NEEDS_APPROVAL", nil, time.Minute, 0, false},
		{"SUCCESS", nil, time.Minute, 0, true},
		{"SUCCESS", nil, 5 * time.Minute, time.Minute, true},
		{"SUCCESS", nil, 9 * time.Minute, swapLimit + time.Second, false},
		{"BUILDING", nil, deployLimit + time.Second, 0, false},
		{"", errors.New("away"), deployLimit + time.Second, 0, false},
	}
	for _, test := range tests {
		r := start(t, "http://127.0.0.1:0", t.TempDir(), "tree1", "d1")
		last := deployed{SHA: "2222222222", Tree: "tree2", ID: "d2", At: now.Add(-test.after), Going: true}
		if test.live > 0 {
			last.Live = now.Add(-test.live)
		}
		r.last = last
		if more := r.step(last, test.status, test.err, now); more != test.more {
			t.Errorf("%s after %s: asks again %v", test.status, test.after, more)
		}
		// Whatever Railway says, the earlier server never claims it worked.
		if got := r.current(); test.more != (got.Asked == AskUpdate) || got.Result.ok() || !test.more && got.Result == nil {
			t.Errorf("%s after %s: %+v", test.status, test.after, got)
		}
	}
}
