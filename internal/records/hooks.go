package records

import (
	"context"
	"database/sql"
	"fmt"
)

// Hooks let platform modules take part in every record write, whichever
// surface it came from. They run inside the write transaction.
//
// A hook must only use the tx it is given (plus GetInTx / PutInTx). Calling a
// Service method or opening the same database from inside a hook deadlocks:
// there is one connection and the write lock is held.

// Change describes one record write. Before hooks may edit New.
type Change struct {
	Op     string // "create" | "update" | "delete"
	Entity string
	ID     string
	Old    map[string]any // nil on create
	New    map[string]any // nil on delete
	Source string
}

type Hook interface {
	Before(ctx context.Context, tx *sql.Tx, change *Change) error
	After(ctx context.Context, tx *sql.Tx, change Change) error
}

// Rejected is returned by a hook to refuse a write. Status is an HTTP status.
type Rejected struct {
	Status  int
	Message string
	Details any
}

func (r *Rejected) Error() string { return r.Message }

const maxHookDepth = 5

type hookDepthKey struct{}

// Use attaches hooks. Call before the service handles requests.
func (s *Service) Use(hooks ...Hook) { s.hooks = append(s.hooks, hooks...) }

func (s *Service) runBefore(ctx context.Context, tx *sql.Tx, change *Change) error {
	for _, hook := range s.hooks {
		if err := hook.Before(ctx, tx, change); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) runAfter(ctx context.Context, tx *sql.Tx, change Change) error {
	for _, hook := range s.hooks {
		if err := hook.After(ctx, tx, change); err != nil {
			return err
		}
	}
	return nil
}

// deeper guards against hooks that write records which re-trigger them.
func deeper(ctx context.Context) (context.Context, error) {
	depth, _ := ctx.Value(hookDepthKey{}).(int)
	if depth >= maxHookDepth {
		return ctx, fmt.Errorf("record hooks nested more than %d writes deep", maxHookDepth)
	}
	return context.WithValue(ctx, hookDepthKey{}, depth+1), nil
}

// GetInTx reads a record inside a transaction.
func GetInTx(ctx context.Context, tx *sql.Tx, entity, id string) (Record, bool, error) {
	return readRow(ctx, tx, entity, id)
}

// PutInTx replaces a record inside a transaction, running validation, events
// and hooks exactly like PutRecord.
func (s *Service) PutInTx(ctx context.Context, tx *sql.Tx, entity, id string, fields map[string]any, source string) (Record, error) {
	ctx, err := deeper(ctx)
	if err != nil {
		return Record{}, err
	}
	return s.putRecordInTransaction(ctx, tx, entity, id, fields, source)
}
