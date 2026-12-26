package rstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sync"

	_ "modernc.org/sqlite"
)

// rstore is qcore's relational storage engine. Every entity becomes a real
// SQLite table named r_<entity>: declared schema fields are real columns,
// undeclared fields land in the _extra JSON overflow column. Events live in
// the events table; timeline references in timeline_refs. This replaces the
// key-value blob engine so data is directly reportable with SQL.

// Engine is the storage contract the records service depends on.
// *Store implements it; the tenant manager wraps it for idle eviction.
type Engine interface {
	View(ctx context.Context, fn func(*sql.Tx) error) error
	Update(ctx context.Context, fn func(*sql.Tx) error) error
}

type Store struct {
	db      *sql.DB
	writeMu sync.Mutex
	path    string
}

var identifierPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS events (
  seq INTEGER PRIMARY KEY,
  at TEXT NOT NULL,
  op TEXT NOT NULL,
  entity TEXT NOT NULL,
  id TEXT NOT NULL,
  version INTEGER NOT NULL,
  source TEXT NOT NULL,
  changed TEXT,
  fields TEXT
);
CREATE INDEX IF NOT EXISTS idx_events_record ON events(entity, id, seq);
CREATE TABLE IF NOT EXISTS timeline_refs (
  seq INTEGER NOT NULL,
  kind TEXT NOT NULL,
  entity TEXT NOT NULL,
  id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_timeline_refs_record ON timeline_refs(entity, id, seq);
CREATE INDEX IF NOT EXISTS idx_timeline_refs_ref ON timeline_refs(id, seq);
CREATE TABLE IF NOT EXISTS schemas (entity TEXT PRIMARY KEY, schema_json TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS field_indexes (entity TEXT NOT NULL, field TEXT NOT NULL, PRIMARY KEY (entity, field));
CREATE TABLE IF NOT EXISTS relations (entity TEXT NOT NULL, field TEXT NOT NULL, target_entity TEXT NOT NULL, PRIMARY KEY (entity, field));
CREATE TABLE IF NOT EXISTS tenants (id TEXT PRIMARY KEY, info TEXT NOT NULL);
`)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Store{db: db, path: path}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) View(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func (s *Store) Update(ctx context.Context, fn func(*sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: false})
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

func validIdent(name string) error {
	if !identifierPattern.MatchString(name) {
		return fmt.Errorf("unsafe SQL identifier %q: want letters, digits, underscores, letter first", name)
	}
	return nil
}

func TableName(entity string) (string, error) {
	if err := validIdent(entity); err != nil {
		return "", err
	}
	return "r_" + entity, nil
}

func ColumnName(field string) (string, error) {
	if err := validIdent(field); err != nil {
		return "", err
	}
	return "f_" + field, nil
}

// fieldColumnType maps the field-type catalog onto SQLite column types.
func FieldColumnType(fieldType string) string {
	switch fieldType {
	case "int":
		return "INTEGER"
	case "number", "float", "currency":
		return "REAL"
	case "bool":
		return "INTEGER"
	default:
		return "TEXT"
	}
}

// EnsureTable creates the entity table with its universal columns if absent:
// id, version, the four audit fields, and the _extra overflow column.
func EnsureTable(ctx context.Context, tx *sql.Tx, entity string) error {
	table, err := TableName(entity)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS "`+table+`" (
  id TEXT PRIMARY KEY,
  version INTEGER NOT NULL,
  created_at TEXT, created_by TEXT, updated_at TEXT, updated_by TEXT,
  _extra TEXT
)`)
	return err
}

// EnsureColumn adds a typed column for a declared field if missing.
func EnsureColumn(ctx context.Context, tx *sql.Tx, entity, field, fieldType string) error {
	table, err := TableName(entity)
	if err != nil {
		return err
	}
	column, err := ColumnName(field)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = tx.ExecContext(ctx, `ALTER TABLE "`+table+`" ADD COLUMN "`+column+`" `+FieldColumnType(fieldType))
	return err
}

// EnsureIndex creates a real SQLite index for a registered entity-field index.
// Undeclared fields index the JSON extraction out of the overflow column.
func EnsureIndex(ctx context.Context, tx *sql.Tx, entity, field string, declared bool) error {
	table, err := TableName(entity)
	if err != nil {
		return err
	}
	column, err := ColumnName(field)
	if err != nil {
		return err
	}
	target := `"` + column + `"`
	if !declared {
		target = `json_extract(_extra, '$.` + field + `')`
	}
	_, err = tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS "ix_`+entity+`_`+field+`" ON "`+table+`" (`+target+`)`)
	return err
}
