package rules

import (
	"context"
	"database/sql"
)

// All returns an object's validation rules, oldest first.
func All(ctx context.Context, tx *sql.Tx, entity string) ([]Rule, error) {
	return list(ctx, tx, entity)
}
