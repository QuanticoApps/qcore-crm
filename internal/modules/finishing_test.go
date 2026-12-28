package modules_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

// While a one-time step runs, a screen is told the update is finishing and a
// program waits for its answer.
func TestScreenIsToldThatAnUpdateIsFinishing(t *testing.T) {
	before, dir := signUpIn(t)
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	runs := 0
	app, err := platform.New(manager, platform.Config{DataDir: dir}, append(modules.All(gsync.Config{DataDir: dir}),
		func(app *platform.App) {
			app.Once("a slow change", func(context.Context, *sql.Tx) error {
				runs++
				<-release
				return nil
			})
		})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	ask := func(screen bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", before.base+"/data/accounts/records", nil)
		r.Header.Set("Authorization", "Bearer "+before.token)
		if screen {
			r.Header.Set("X-Crm-Screen", "1")
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}

	// The screen that is first, and so starts the step, is answered all the same.
	w := ask(true)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("X-Crm-Finishing-Update") != "1" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("while the step runs: %d %v %s", w.Code, w.Header(), w.Body)
	}
	program := make(chan int)
	go func() { program <- ask(false).Code }()
	select {
	case code := <-program:
		t.Fatalf("a program was answered %d before the step was done", code)
	case <-time.After(1500 * time.Millisecond):
	}
	close(release)
	if code := <-program; code != http.StatusOK {
		t.Fatalf("the program got %d", code)
	}
	if code := ask(true).Code; code != http.StatusOK || runs != 1 {
		t.Fatalf("after the step: %d, run %d times", code, runs)
	}
}
