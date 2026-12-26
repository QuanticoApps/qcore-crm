package records

import (
	"context"
	"database/sql"
)

// Write-time timeline index, maintained in appendEvent — the single funnel
// every mutation passes through. Each event inserts rows into
// timeline_refs: one mutation row for the record itself, plus one
// reference row per distinct id string mentioned in the event state.
// Reads never scan the log.

func indexEventForTimeline(ctx context.Context, tx *sql.Tx, ev Event) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO timeline_refs (seq, kind, entity, id) VALUES (?, 'mutation', ?, ?)`,
		int64(ev.Seq), ev.Entity, ev.ID); err != nil {
		return err
	}
	for _, value := range referenceStringsInEvent(ev) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO timeline_refs (seq, kind, entity, id) VALUES (?, 'reference', ?, ?)`,
			int64(ev.Seq), ev.Entity, value); err != nil {
			return err
		}
	}
	return nil
}

func referenceStringsInEvent(ev Event) []string {
	seen := map[string]bool{}
	var out []string
	var collect func(value any)
	collect = func(value any) {
		switch typed := value.(type) {
		case string:
			if typed != "" && !seen[typed] {
				seen[typed] = true
				out = append(out, typed)
			}
		case []string:
			for _, item := range typed {
				collect(item)
			}
		case []any:
			for _, item := range typed {
				collect(item)
			}
		}
	}
	for _, value := range ev.Fields {
		collect(value)
	}
	return out
}
