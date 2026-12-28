package records

import (
	"context"
	"database/sql"

	"github.com/fastcrm/qcore/internal/rstore"
)

// InsertInTx stores a record as it is given, its version and time stamps
// included, with no hooks, checks or history. It is for moving what is stored
// already, never for a new write.
func InsertInTx(ctx context.Context, tx *sql.Tx, entity, id string, version uint64, fields map[string]any) error {
	schema, found, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return err
	}
	if err := rstore.EnsureTable(ctx, tx, entity); err != nil {
		return err
	}
	return writeRow(ctx, tx, entity, id, version, fields, schema, found)
}
