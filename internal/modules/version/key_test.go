package version

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// bare is a server on Railway with no token in a variable.
func bare(url, dir string) *railway {
	env := map[string]string{"RAILWAY_PROJECT_ID": "p1", "RAILWAY_SERVICE_ID": "s1", "RAILWAY_ENVIRONMENT_ID": "e1",
		"RAILWAY_ENVIRONMENT_NAME": "production", "QCORE_VERSIONS_URL": url, "QCORE_RAILWAY_API": url}
	r := newRailway(Info{}, dir, func(name string) string { return env[name] })
	r.tree, r.followEvery, r.settle = "tree1", time.Hour, 0
	return r
}

func TestPastedKey(t *testing.T) {
	for header, kind := range map[string]string{"Project-Access-Token": projectKey, "Authorization": wideKey} {
		server := httptest.NewServer(&standIn{kind: header})
		dir := t.TempDir()
		r := bare(server.URL, dir)
		if got := r.current(); got.CanUpdate || got.Key.Saved || !got.Key.CanSave {
			t.Fatalf("before a key: %+v", got.Key)
		}
		for _, bad := range []string{"", "two words", "some-other-key", "kéy", strings.Repeat("k", maxKey+1)} {
			if err := r.saveKey(bad, time.Now()); err == nil || bad != "" && strings.Contains(err.Error(), bad) {
				t.Fatalf("%q: %v", bad, err)
			}
		}
		if _, err := os.Stat(keyFile(dir)); err == nil || r.current().CanUpdate {
			t.Fatal("a refused key was kept")
		}
		if err := r.saveKey(" "+testToken+"\n", time.Now()); err != nil {
			t.Fatal(err)
		}
		// In use at once, and in the next server on the same data.
		for _, now := range []*railway{r, bare(server.URL, dir)} {
			got := now.current()
			if !got.CanUpdate || !got.Key.Saved || got.Key.Kind != kind || got.Key.Ends != "en-1" {
				t.Fatalf("%s, saved: %+v", kind, got.Key)
			}
			if told, _ := json.Marshal(got); strings.Contains(string(told), testToken) {
				t.Fatal("the key is told")
			}
		}
		if err := r.saveKey("some-other-key", time.Now()); err == nil || r.asker().token != testToken {
			t.Fatal("a refused key took the place of the one that works")
		}
		server.Close()
		if err := r.saveKey(testToken, time.Now()); err == nil || !strings.Contains(err.Error(), "did not answer") {
			t.Fatalf("with Railway away: %v", err)
		}
		if err := setAuto(dir, true); err != nil {
			t.Fatal(err)
		}
		if err := r.removeKey(); err != nil {
			t.Fatal(err)
		}
		if got := r.current(); got.CanUpdate || got.Key.Saved || got.Auto || bare(server.URL, dir).asker() != nil {
			t.Fatalf("after Remove: %+v", got)
		}
	}
}

// A project key of another environment would be refused at each update.
func TestKeyForAnotherPlace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"projectToken":{"projectId":"p1","environmentId":"e2"}}}`))
	}))
	defer server.Close()
	r := bare(server.URL, t.TempDir())
	if err := r.saveKey(testToken, time.Now()); err == nil || !strings.Contains(err.Error(), "production") || r.asker() != nil {
		t.Fatalf("a key for another environment: %v", err)
	}
}

func TestVariableWins(t *testing.T) {
	dir := t.TempDir()
	if err := writeKey(dir, savedKey{Key: "saved-key-1234", Kind: projectKey}); err != nil {
		t.Fatal(err)
	}
	r := start(t, "http://127.0.0.1:0", dir, "tree1", "d1") // has the variable
	if got := r.current().Key; r.asker().token != testToken || !got.Variable || !got.Saved || got.CanSave {
		t.Fatalf("both there: %+v", got)
	}
	if err := setAuto(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := r.removeKey(); err != nil || r.asker().token != testToken || !r.current().Auto {
		t.Fatalf("removing the saved one touched the variable: %v", err)
	}
}
