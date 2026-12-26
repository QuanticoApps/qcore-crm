package records

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/fastcrm/qcore/internal/rstore"
)

// EraseEntityInTx removes everything stored for an entity, for good: its
// rows, their history, the pointers other histories keep to those rows, and
// its schema, indexes and relations. An entity made again under the same
// name starts empty. Fields on other entities that link here are the
// caller's to remove, with EraseFieldInTx.
func EraseEntityInTx(ctx context.Context, tx *sql.Tx, entity string) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	for _, statement := range []string{
		// Every id the entity ever held is in its history, deleted rows too.
		`DELETE FROM timeline_refs WHERE entity = ?1 OR id IN (SELECT id FROM events WHERE entity = ?1)`,
		`DELETE FROM events WHERE entity = ?1`,
		`DELETE FROM schemas WHERE entity = ?1`,
		`DELETE FROM field_indexes WHERE entity = ?1`,
		`DELETE FROM relations WHERE entity = ?1 OR target_entity = ?1`,
	} {
		if _, err := tx.ExecContext(ctx, statement, entity); err != nil {
			return err
		}
	}
	// Its indexes go with the table.
	_, err = tx.ExecContext(ctx, `DROP TABLE IF EXISTS "`+table+`"`)
	return err
}

// EraseFieldInTx removes a field's stored values for good: its column in
// the rows (and, for a link, the linked name kept beside it), any copy in
// the overflow column, and its values in the rows' history. The field leaves
// the schema, so a field made again under the same name starts empty.
func EraseFieldInTx(ctx context.Context, tx *sql.Tx, entity, field string) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return err
	}
	names := []string{field}
	if schema.Fields[field].Type == "link" {
		names = append(names, linkNameField(field))
	}
	for _, statement := range []string{
		`DELETE FROM field_indexes WHERE entity = ? AND field = ?`,
		`DELETE FROM relations WHERE entity = ? AND field = ?`,
	} {
		if _, err := tx.ExecContext(ctx, statement, entity, field); err != nil {
			return err
		}
	}
	// A column cannot be dropped while an index is on it.
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS "ix_`+entity+`_`+field+`"`); err != nil {
		return err
	}
	for _, name := range names {
		column, err := rstore.ColumnName(name)
		if err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) > 0 FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&exists); err != nil {
			return err
		}
		if exists {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE "`+table+`" DROP COLUMN "`+column+`"`); err != nil {
				return err
			}
		}
		// The name passed ColumnName, so it is safe inside a JSON path.
		path := `'$.` + name + `'`
		if _, err := tx.ExecContext(ctx,
			`UPDATE "`+table+`" SET _extra = json_remove(_extra, `+path+`) WHERE _extra IS NOT NULL`); err != nil && !isMissingTable(err) {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE events SET fields = json_remove(fields, `+path+`) WHERE entity = ? AND fields IS NOT NULL`, entity); err != nil {
			return err
		}
		// The history also lists which fields each save changed.
		if _, err := tx.ExecContext(ctx, `UPDATE events SET changed =
			(SELECT NULLIF(json_group_array(value), '[]') FROM json_each(events.changed) WHERE value <> ?2)
			WHERE entity = ?1 AND changed IS NOT NULL`, entity, name); err != nil {
			return err
		}
	}
	// The timeline index lists every text value a save held, the erased ones
	// too, so it is rebuilt for this entity from what the history now holds.
	for _, statement := range []string{
		`DELETE FROM timeline_refs WHERE entity = ?1 AND kind = 'reference'`,
		`INSERT INTO timeline_refs (seq, kind, entity, id)
			SELECT DISTINCT e.seq, 'reference', e.entity, top.value FROM events e, json_each(e.fields) top
			WHERE e.entity = ?1 AND e.fields IS NOT NULL AND top.type = 'text' AND top.value <> ''
			UNION
			SELECT DISTINCT e.seq, 'reference', e.entity, item.value FROM events e, json_each(e.fields) top, json_each(top.value) item
			WHERE e.entity = ?1 AND e.fields IS NOT NULL AND top.type = 'array' AND item.type = 'text' AND item.value <> ''`,
	} {
		if _, err := tx.ExecContext(ctx, statement, entity); err != nil {
			return err
		}
	}
	if _, declared := schema.Fields[field]; !hasSchema || !declared {
		return nil
	}
	delete(schema.Fields, field)
	encoded, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE schemas SET schema_json = ? WHERE entity = ?`, string(encoded), entity)
	return err
}
