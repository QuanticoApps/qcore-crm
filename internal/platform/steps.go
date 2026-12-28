package platform

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"time"
)

// A screen says who it is with screenHeader. While a one-time step runs, it is
// told so with finishingHeader and asks again, where it would sit blank. A
// program waits as for any slow answer, so that nothing it sends is turned away.
const (
	screenHeader    = "X-Crm-Screen"
	finishingHeader = "X-Crm-Finishing-Update"
	screenWait      = time.Second // how long a screen waits before it is told
)

// step is a change made once to data an earlier version stored.
type step struct {
	name string
	run  func(context.Context, *sql.Tx) error
}

// Once adds a change to make a single time in every tenant, after the standard
// CRM is set up: turning what an earlier version stored into today's form. It
// is remembered in the transaction that makes it, so it happens whole or not at
// all, and never twice. In a new CRM it finds nothing to change.
func (a *App) Once(name string, run func(context.Context, *sql.Tx) error) {
	a.steps = append(a.steps, step{name, run})
}

// catchUp brings a CRM made by an earlier version up to date as it is first
// opened, before a job, a program or a screen can meet the old data. A CRM not
// set up yet has nothing to bring.
func (a *App) catchUp(ctx context.Context, t *Tenant) error {
	var done, schemas int
	err := t.DB.View(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM m_platform_steps), (SELECT COUNT(*) FROM schemas)`).Scan(&done, &schemas)
	})
	if err != nil || schemas == 0 || done >= len(a.steps) {
		return err
	}
	a.finishing.Store(true)
	defer a.finishing.Store(false)
	// Whoever asked first may leave; the work goes on.
	ctx = context.WithoutCancel(ctx)
	if err := a.setUp(ctx, t); err != nil {
		log.Printf("%s: setting up after an update: %v", t.ID, err)
		return err
	}
	return a.takeSteps(ctx, t)
}

// openFor opens the tenant a request names. A screen is not kept waiting for a
// one-time step, even the screen whose request started it.
func (a *App) openFor(w http.ResponseWriter, r *http.Request) (*Tenant, error) {
	ctx, id := r.Context(), r.PathValue("tenant")
	if r.Header.Get(screenHeader) == "" {
		return a.Tenant(ctx, id)
	}
	var t *Tenant
	var err error
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		t, err = a.Tenant(context.WithoutCancel(ctx), id)
	}()
	for {
		select {
		case <-opened:
			return t, err
		case <-time.After(screenWait):
			if a.finishing.Load() {
				w.Header().Set(finishingHeader, "1")
				w.Header().Set("Retry-After", "2")
				return nil, Errorf(http.StatusServiceUnavailable, "Finishing the update. This can take a minute.")
			}
		}
	}
}

// takeSteps makes every change not made yet. A failure is logged and tried
// again at the next set-up; the CRM still opens.
func (a *App) takeSteps(ctx context.Context, t *Tenant) error {
	for _, s := range a.steps {
		err := t.DB.Update(ctx, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO m_platform_steps (name) VALUES (?)`, s.name)
			if err != nil {
				return err
			}
			if first, err := result.RowsAffected(); err != nil || first == 0 {
				return err
			}
			return s.run(ctx, tx)
		})
		if err != nil {
			log.Printf("%s: bringing stored data up to date (%s): %v", t.ID, s.name, err)
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}
