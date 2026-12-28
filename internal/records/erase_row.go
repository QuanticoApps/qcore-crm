package records

import (
	"context"
	"database/sql"

	"github.com/fastcrm/qcore/internal/rstore"
)

// EraseRowInTx removes one row for good: the row, its history, and the
// pointers its history keeps. DeleteInTx leaves the history behind.
func EraseRowInTx(ctx context.Context, tx *sql.Tx, entity, id string) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	for _, statement := range []string{
		`DELETE FROM timeline_refs WHERE seq IN (SELECT seq FROM events WHERE entity = ?1 AND id = ?2)`,
		`DELETE FROM events WHERE entity = ?1 AND id = ?2`,
	} {
		if _, err := tx.ExecContext(ctx, statement, entity, id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM "`+table+`" WHERE id = ?`, id)
	return err
}
