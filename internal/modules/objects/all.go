package objects

import (
	"context"
	"database/sql"
)

// All returns every object the CRM shows, by name. Deleted tabs are left out.
func All(ctx context.Context, tx *sql.Tx) ([]Object, error) {
	return readAll[Object](ctx, tx, `SELECT data FROM m_objects_entities WHERE instr(name, '__del') = 0 ORDER BY name`)
}
