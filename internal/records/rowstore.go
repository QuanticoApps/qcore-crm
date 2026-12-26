package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fastcrm/qcore/internal/rstore"
)

// Row mapping: every record is one row in r_<entity>. Declared schema
// fields are real typed columns (f_<field>); undeclared fields overflow
// into the _extra JSON column. Link fields keep the linked name:
// account_id additionally maintains f_account_name, resolved at write
// time, so reports need no joins for display names. The four audit
// fields are universal columns.

var auditColumns = []string{"created_at", "created_by", "updated_at", "updated_by"}

func linkNameField(field string) string {
	return strings.TrimSuffix(field, "_id") + "_name"
}

// convertValueForColumn shapes a validated field value for its column type.
func convertValueForColumn(spec FieldSchema, value any) (any, error) {
	switch spec.Type {
	case "number", "float", "currency":
		num, ok := numberValue(value)
		if !ok {
			return nil, fmt.Errorf("not a number")
		}
		return num, nil
	case "int":
		num, ok := numberValue(value)
		if !ok {
			return nil, fmt.Errorf("not a number")
		}
		return int64(num), nil
	case "bool":
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("not a bool")
		}
		if b {
			return int64(1), nil
		}
		return int64(0), nil
	case "multiEnum", "linkMultiple", "address":
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		return string(encoded), nil
	default:
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("not a string")
		}
		return text, nil
	}
}

// convertValueFromColumn restores a column value to its JSON shape.
func convertValueFromColumn(spec FieldSchema, value any) any {
	switch spec.Type {
	case "bool":
		if num, ok := value.(int64); ok {
			return num != 0
		}
		return value
	case "multiEnum", "linkMultiple", "address":
		if text, ok := value.(string); ok {
			var decoded any
			if err := json.Unmarshal([]byte(text), &decoded); err == nil {
				return decoded
			}
		}
		return value
	default:
		return value
	}
}

// writeRow upserts one record row. fields must already be schema-validated
// and audit-stamped.
func writeRow(ctx context.Context, tx *sql.Tx, entity, id string, version uint64, fields map[string]any, schema EntitySchema, hasSchema bool) error {
	table, err := rstore.TableName(entity)
	if err != nil {
		return err
	}
	columns := []string{"id", "version"}
	values := []any{id, int64(version)}
	extra := map[string]any{}
	for _, audit := range auditColumns {
		columns = append(columns, audit)
		if value, ok := fields[audit].(string); ok {
			values = append(values, value)
		} else {
			values = append(values, nil)
		}
	}
	for name, value := range fields {
		if name == "id" || name == "version" || isSystemField(name) {
			continue
		}
		spec, declared := schema.Fields[name]
		if !hasSchema || !declared {
			extra[name] = value
			continue
		}
		column, err := rstore.ColumnName(name)
		if err != nil {
			return err
		}
		converted, err := convertValueForColumn(spec, value)
		if err != nil {
			return fmt.Errorf("field %s: %w", name, err)
		}
		columns = append(columns, `"`+column+`"`)
		values = append(values, converted)
		if spec.Type == "link" && spec.LinkEntity != "" {
			nameColumn, err := rstore.ColumnName(linkNameField(name))
			if err != nil {
				return err
			}
			var linkedName any
			if target, found, err := readRow(ctx, tx, spec.LinkEntity, converted.(string)); err != nil {
				return err
			} else if found {
				linkedName, _ = target.Fields["name"].(string)
			}
			columns = append(columns, `"`+nameColumn+`"`)
			values = append(values, linkedName)
		}
	}
	if len(extra) > 0 {
		encoded, err := json.Marshal(extra)
		if err != nil {
			return err
		}
		columns = append(columns, "_extra")
		values = append(values, string(encoded))
	}
	placeholders := make([]string, len(columns))
	for i := range columns {
		placeholders[i] = "?"
	}
	_, err = tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO "`+table+`" (`+strings.Join(columns, ", ")+`) VALUES (`+strings.Join(placeholders, ", ")+`)`,
		values...)
	return err
}

// readRow loads one row and reconstructs the record. Declared columns win;
// NULL declared columns fall back to the overflow copy (pre-schema writes).
func readRow(ctx context.Context, tx *sql.Tx, entity, id string) (Record, bool, error) {
	table, err := rstore.TableName(entity)
	if err != nil {
		return Record{}, false, err
	}
	rows, err := scanRows(ctx, tx, `SELECT * FROM "`+table+`" WHERE id = ?`, []any{id})
	if err != nil {
		if isMissingTable(err) {
			return Record{}, false, nil
		}
		return Record{}, false, err
	}
	if len(rows) == 0 {
		return Record{}, false, nil
	}
	rec, err := recordFromRow(ctx, tx, entity, rows[0])
	return rec, err == nil, err
}

func isMissingTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

// scanRows runs a query and returns each row as a column->value map.
func scanRows(ctx context.Context, tx *sql.Tx, query string, args []any) ([]map[string]any, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		cells := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range cells {
			pointers[i] = &cells[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, column := range columns {
			row[column] = cells[i]
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// recordFromRow rebuilds a Record from a row map, merging overflow JSON
// with declared typed columns.
func recordFromRow(ctx context.Context, tx *sql.Tx, entity string, row map[string]any) (Record, error) {
	id, _ := row["id"].(string)
	version, _ := row["version"].(int64)
	fields := map[string]any{}
	if extraText, ok := row["_extra"].(string); ok && extraText != "" {
		if err := json.Unmarshal([]byte(extraText), &fields); err != nil {
			return Record{}, fmt.Errorf("corrupt overflow on %s/%s: %w", entity, id, err)
		}
	}
	for _, audit := range auditColumns {
		if value, ok := row[audit].(string); ok && value != "" {
			fields[audit] = value
		}
	}
	schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return Record{}, err
	}
	if hasSchema {
		for name, spec := range schema.Fields {
			column, err := rstore.ColumnName(name)
			if err != nil {
				return Record{}, err
			}
			value, present := row[column]
			if !present || value == nil {
				continue
			}
			fields[name] = convertValueFromColumn(spec, value)
			if spec.Type == "link" {
				nameColumn, err := rstore.ColumnName(linkNameField(name))
				if err != nil {
					return Record{}, err
				}
				if linkedName, ok := row[nameColumn].(string); ok && linkedName != "" {
					fields[linkNameField(name)] = linkedName
				}
			}
		}
	}
	rec := Record{Entity: entity, ID: id, Version: uint64(version), Fields: fields}
	if updatedAt, ok := row["updated_at"].(string); ok && updatedAt != "" {
		if parsed, err := parseRFC3339(updatedAt); err == nil {
			rec.UpdatedAt = parsed
		}
	}
	return rec, nil
}
