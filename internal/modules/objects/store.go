package objects

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

func readOne[T any](ctx context.Context, tx *sql.Tx, query string, args ...any) (T, bool, error) {
	var out T
	var data string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	return out, true, json.Unmarshal([]byte(data), &out)
}

func readAll[T any](ctx context.Context, tx *sql.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var data string
		var item T
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func loadObject(ctx context.Context, tx *sql.Tx, name string) (Object, bool, error) {
	return readOne[Object](ctx, tx, `SELECT data FROM m_objects_entities WHERE name = ?`, name)
}

func saveObject(ctx context.Context, tx *sql.Tx, o Object) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO m_objects_entities (name, data) VALUES (?, ?)`, o.Name, string(data))
	return err
}

// loadFields returns an entity's definitions in display order.
func loadFields(ctx context.Context, tx *sql.Tx, entity string) ([]Field, error) {
	fields, err := readAll[Field](ctx, tx, `SELECT data FROM m_objects_fields WHERE entity = ?`, entity)
	slices.SortFunc(fields, func(a, b Field) int {
		return cmp.Or(cmp.Compare(a.SortOrder, b.SortOrder), cmp.Compare(a.Name, b.Name))
	})
	return fields, err
}

func saveField(ctx context.Context, tx *sql.Tx, f Field) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO m_objects_fields (entity, name, data) VALUES (?, ?, ?)`, f.Entity, f.Name, string(data))
	return err
}
