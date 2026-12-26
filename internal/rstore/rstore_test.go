package rstore

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestEnsureTableCreatesUniversalColumns(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	err := store.Update(ctx, func(tx *sql.Tx) error {
		if err := EnsureTable(ctx, tx, "contacts"); err != nil {
			return err
		}
		if err := EnsureColumn(ctx, tx, "contacts", "first_name", "string"); err != nil {
			return err
		}
		if err := EnsureColumn(ctx, tx, "contacts", "amount", "currency"); err != nil {
			return err
		}
		return EnsureIndex(ctx, tx, "contacts", "first_name", true)
	})
	if err != nil {
		t.Fatal(err)
	}

	err = store.View(ctx, func(tx *sql.Tx) error {
		var columns []string
		rows, err := tx.QueryContext(ctx, `SELECT name, type FROM pragma_table_info('r_contacts')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		types := map[string]string{}
		for rows.Next() {
			var name, ctype string
			if err := rows.Scan(&name, &ctype); err != nil {
				return err
			}
			types[name] = ctype
			columns = append(columns, name)
		}
		for _, want := range []string{"id", "version", "created_at", "updated_at", "_extra", "f_first_name", "f_amount"} {
			if _, ok := types[want]; !ok {
				t.Fatalf("missing column %s in %v", want, columns)
			}
		}
		if types["f_amount"] != "REAL" {
			t.Fatalf("want f_amount REAL, got %s", types["f_amount"])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEnsureColumnIdempotent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	err := store.Update(ctx, func(tx *sql.Tx) error {
		if err := EnsureTable(ctx, tx, "contacts"); err != nil {
			return err
		}
		if err := EnsureColumn(ctx, tx, "contacts", "first_name", "string"); err != nil {
			return err
		}
		return EnsureColumn(ctx, tx, "contacts", "first_name", "string")
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnsafeIdentifiersRejected(t *testing.T) {
	if _, err := TableName("contacts; DROP TABLE users"); err == nil {
		t.Fatal("want rejection of unsafe entity name")
	}
	if _, err := ColumnName("na me"); err == nil {
		t.Fatal("want rejection of space in field name")
	}
}

type sliceWriter struct{ data *[]byte }

func newSliceWriter(data *[]byte) *sliceWriter { return &sliceWriter{data: data} }
func (w *sliceWriter) Write(p []byte) (int, error) {
	*w.data = append(*w.data, p...)
	return len(p), nil
}
