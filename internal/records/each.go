package records

import (
	"context"
	"database/sql"

	"github.com/fastcrm/qcore/internal/rstore"
)

// eachBatch is how many records Each reads at a time.
const eachBatch = 500

// Each calls fn with every record of an entity in id order. It reads a batch
// at a time, so memory stays small however many records there are.
func (s *Service) Each(ctx context.Context, entity string, fn func(Record) error) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	after := ""
	for {
		var batch []Record
		err := s.store.View(ctx, func(tx *sql.Tx) error {
			rows, err := scanRows(ctx, tx, `SELECT * FROM "`+table+`" WHERE id > ? ORDER BY id LIMIT ?`, []any{after, eachBatch})
			if isMissingTable(err) {
				return nil // nothing written yet
			}
			if err != nil {
				return err
			}
			for _, row := range rows {
				record, err := recordFromRow(ctx, tx, entity, row)
				if err != nil {
					return err
				}
				batch = append(batch, record)
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, record := range batch {
			if err := fn(record); err != nil {
				return err
			}
		}
		if len(batch) < eachBatch {
			return nil
		}
		after = batch[len(batch)-1].ID
	}
}
