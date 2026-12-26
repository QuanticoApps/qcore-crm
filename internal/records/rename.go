package records

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/fastcrm/qcore/internal/rstore"
)

// Renames move everything the store keeps under a name: the table or column
// with its rows, the schema, indexes, relations and history. They run inside
// the caller's transaction, so a rename happens whole or not at all. Callers
// make sure the new name is free.

// RenameEntity gives an entity a new name.
func RenameEntity(ctx context.Context, tx *sql.Tx, from, to string) error {
	oldTable, err := rstore.TableName(from)
	if err != nil {
		return err
	}
	newTable, err := rstore.TableName(to)
	if err != nil {
		return err
	}
	indexed, err := indexedFields(ctx, tx, from)
	if err != nil {
		return err
	}
	for _, field := range indexed {
		if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS "ix_`+from+`_`+field+`"`); err != nil {
			return err
		}
	}
	if exists, err := tableExists(ctx, tx, oldTable); err != nil {
		return err
	} else if exists {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE "`+oldTable+`" RENAME TO "`+newTable+`"`); err != nil {
			return err
		}
	}
	schema, found, err := loadSchemaInTransaction(ctx, tx, from)
	if err != nil {
		return err
	}
	if found {
		schema.Entity = to
		if err := saveSchema(ctx, tx, schema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM schemas WHERE entity = ?`, from); err != nil {
			return err
		}
	}
	// Links from other entities, and from this one to itself, follow.
	others, err := allSchemas(ctx, tx)
	if err != nil {
		return err
	}
	for _, other := range others {
		changed := false
		for name, spec := range other.Fields {
			if spec.LinkEntity == from {
				spec.LinkEntity, changed = to, true
				other.Fields[name] = spec
			}
		}
		if changed {
			if err := saveSchema(ctx, tx, other); err != nil {
				return err
			}
		}
	}
	for _, statement := range []string{
		`UPDATE field_indexes SET entity = ?2 WHERE entity = ?1`,
		`UPDATE relations SET entity = ?2 WHERE entity = ?1`,
		`UPDATE relations SET target_entity = ?2 WHERE target_entity = ?1`,
		`UPDATE events SET entity = ?2 WHERE entity = ?1`,
		`UPDATE timeline_refs SET entity = ?2 WHERE entity = ?1`,
	} {
		if _, err := tx.ExecContext(ctx, statement, from, to); err != nil {
			return err
		}
	}
	for _, field := range indexed {
		_, declared := schema.Fields[field]
		if err := rstore.EnsureTable(ctx, tx, to); err != nil {
			return err
		}
		if err := rstore.EnsureIndex(ctx, tx, to, field, declared && found); err != nil {
			return err
		}
	}
	return nil
}

// RenameField gives one field of an entity a new name. A link's name column
// moves with it. History keeps the name each change was made under.
func RenameField(ctx context.Context, tx *sql.Tx, entity, from, to string) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	if _, err := rstore.ColumnName(to); err != nil {
		return err
	}
	schema, found, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return err
	}
	spec, declared := schema.Fields[from]
	declared = declared && found
	var indexed bool
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM field_indexes WHERE entity = ? AND field = ?`,
		entity, from).Scan(&indexed); err != nil {
		return err
	}
	if indexed {
		if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS "ix_`+entity+`_`+from+`"`); err != nil {
			return err
		}
	}
	columns := map[string]string{from: to}
	if spec.Type == "link" {
		columns[linkNameField(from)] = linkNameField(to)
	}
	for old, renamed := range columns {
		if exists, err := columnExists(ctx, tx, table, "f_"+old); err != nil {
			return err
		} else if exists {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE "`+table+`" RENAME COLUMN "f_`+old+`" TO "f_`+renamed+`"`); err != nil {
				return err
			}
		}
		// Values written before the field had a column, and the copy of a
		// link's name, sit in the overflow under the same name.
		if err := renameOverflowKey(ctx, tx, table, old, renamed); err != nil {
			return err
		}
	}
	if declared {
		delete(schema.Fields, from)
		schema.Fields[to] = spec
		if err := saveSchema(ctx, tx, schema); err != nil {
			return err
		}
	}
	for _, statement := range []string{
		`UPDATE field_indexes SET field = ?3 WHERE entity = ?1 AND field = ?2`,
		`UPDATE relations SET field = ?3 WHERE entity = ?1 AND field = ?2`,
	} {
		if _, err := tx.ExecContext(ctx, statement, entity, from, to); err != nil {
			return err
		}
	}
	if indexed {
		return rstore.EnsureIndex(ctx, tx, entity, to, declared)
	}
	return nil
}

// renameOverflowKey moves a value kept in the overflow to its new name.
func renameOverflowKey(ctx context.Context, tx *sql.Tx, table, from, to string) error {
	rows, err := scanRows(ctx, tx,
		`SELECT id, _extra FROM "`+table+`" WHERE json_valid(_extra) AND json_type(_extra, '$.`+from+`') IS NOT NULL`, nil)
	if err != nil {
		if isMissingTable(err) {
			return nil
		}
		return err
	}
	for _, row := range rows {
		text, _ := row["_extra"].(string)
		extra := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(text), &extra); err != nil {
			return err
		}
		if _, taken := extra[to]; !taken {
			extra[to] = extra[from]
		}
		delete(extra, from)
		encoded, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "`+table+`" SET _extra = ? WHERE id = ?`, string(encoded), row["id"]); err != nil {
			return err
		}
	}
	return nil
}

// NameTaken reports whether the store already keeps something under an
// entity name, or under a field name of an entity.
func NameTaken(ctx context.Context, tx *sql.Tx, entity, field string) (bool, error) {
	table, err := rstore.TableName(entity)
	if err != nil {
		return false, err
	}
	schema, found, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return false, err
	}
	if field == "" {
		exists, err := tableExists(ctx, tx, table)
		return found || exists, err
	}
	if _, declared := schema.Fields[field]; declared {
		return true, nil
	}
	return columnExists(ctx, tx, table, "f_"+field)
}

func saveSchema(ctx context.Context, tx *sql.Tx, schema EntitySchema) error {
	encoded, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO schemas (entity, schema_json) VALUES (?, ?)`, schema.Entity, string(encoded))
	return err
}

func allSchemas(ctx context.Context, tx *sql.Tx) ([]EntitySchema, error) {
	rows, err := tx.QueryContext(ctx, `SELECT schema_json FROM schemas ORDER BY entity`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EntitySchema
	for rows.Next() {
		var encoded string
		var schema EntitySchema
		if err := rows.Scan(&encoded); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(encoded), &schema); err != nil {
			return nil, err
		}
		out = append(out, schema)
	}
	return out, rows.Err()
}

func tableExists(ctx context.Context, tx *sql.Tx, table string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&exists)
	return exists, err
}

func columnExists(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&exists)
	return exists, err
}
