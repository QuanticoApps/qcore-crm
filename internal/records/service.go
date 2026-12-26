package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/fastcrm/qcore/internal/rstore"
)

// Storage is relational: every entity is a real SQLite table (see
// rowstore.go), events are rows in the events table, and field indexes are
// real SQLite indexes. No key-value blobs anywhere.

type Record struct {
	Entity    string         `json:"entity"`
	ID        string         `json:"id"`
	Version   uint64         `json:"version"`
	Fields    map[string]any `json:"fields"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type Event struct {
	Seq     uint64         `json:"seq"`
	At      time.Time      `json:"at"`
	Op      string         `json:"op"` // "put" | "delete"
	Entity  string         `json:"entity"`
	ID      string         `json:"id"`
	Fields  map[string]any `json:"fields,omitempty"`
	Version uint64         `json:"version"`
	Source  string         `json:"source"`
	Changed []string       `json:"changed,omitempty"`
}

type Service struct {
	store rstore.Engine
	now   func() time.Time
	hooks []Hook
}

func NewService(store rstore.Engine) *Service {
	return &Service{store: store, now: time.Now}
}

func parseRFC3339(text string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, text)
}

func (s *Service) PutRecord(ctx context.Context, entity, id string, fields map[string]any, source string) (Record, error) {
	var out Record
	err := s.store.Update(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.putRecordInTransaction(ctx, tx, entity, id, fields, source)
		return err
	})
	return out, err
}

func (s *Service) putRecordInTransaction(ctx context.Context, tx *sql.Tx, entity, id string, fields map[string]any, source string) (Record, error) {
	var version uint64
	var oldFields map[string]any
	old, found, err := readRow(ctx, tx, entity, id)
	if err != nil {
		return Record{}, err
	}
	if found {
		version = old.Version
		oldFields = old.Fields
	}
	change := Change{Op: "create", Entity: entity, ID: id, New: fields, Source: source}
	if found {
		change.Op, change.Old = "update", oldFields
	}
	if fields == nil {
		fields = map[string]any{}
		change.New = fields
	}
	if err := s.runBefore(ctx, tx, &change); err != nil {
		return Record{}, err
	}
	fields = change.New
	stampAuditFields(ctx, fields, oldFields, source, s.now().UTC().Format(time.RFC3339Nano))
	schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return Record{}, err
	}
	if hasSchema {
		if err := validateFieldsAgainstSchema(schema, fields, oldFields); err != nil {
			return Record{}, err
		}
	}
	if err := enforceRelationReferences(ctx, tx, entity, id, fields); err != nil {
		return Record{}, err
	}
	if err := rstore.EnsureTable(ctx, tx, entity); err != nil {
		return Record{}, err
	}
	if hasSchema {
		for name, spec := range schema.Fields {
			if err := rstore.EnsureColumn(ctx, tx, entity, name, spec.Type); err != nil {
				return Record{}, err
			}
			if spec.Type == "link" {
				if err := rstore.EnsureColumn(ctx, tx, entity, linkNameField(name), "string"); err != nil {
					return Record{}, err
				}
			}
		}
	}
	version++
	if err := writeRow(ctx, tx, entity, id, version, fields, schema, hasSchema); err != nil {
		return Record{}, err
	}
	rec := Record{Entity: entity, ID: id, Version: version, Fields: fields, UpdatedAt: s.now().UTC()}
	if err := appendEvent(ctx, tx, s.now().UTC(), Event{
		Op: "put", Entity: entity, ID: id, Fields: fields, Version: version, Source: source,
		Changed: changedFieldNames(oldFields, fields),
	}); err != nil {
		return Record{}, err
	}
	if err := s.runAfter(ctx, tx, change); err != nil {
		return Record{}, err
	}
	return rec, nil
}

func (s *Service) GetRecord(ctx context.Context, entity, id string) (Record, bool, error) {
	var rec Record
	found := false
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		var err error
		rec, found, err = readRow(ctx, tx, entity, id)
		return err
	})
	return rec, found, err
}

func (s *Service) ScanRecords(ctx context.Context, entity, prefix string, limit int) ([]Record, error) {
	var out []Record
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		table, err := rstore.TableName(entity)
		if err != nil {
			return err
		}
		query := `SELECT * FROM "` + table + `"`
		args := []any{}
		if prefix != "" {
			query += ` WHERE id LIKE ?`
			args = append(args, prefix+"%")
		}
		query += ` ORDER BY id`
		if limit > 0 {
			query += fmt.Sprintf(` LIMIT %d`, limit)
		}
		rows, err := scanRows(ctx, tx, query, args)
		if isMissingTable(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, row := range rows {
			rec, err := recordFromRow(ctx, tx, entity, row)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return nil
	})
	return out, err
}

// DeleteRecord removes a record. Referenced records are protected: the delete
// fails fast unless nullifyReferences is set, in which case every inbound
// reference field is nulled in the same transaction — an explicit cascade.
func (s *Service) DeleteRecord(ctx context.Context, entity, id, source string, nullifyReferences bool) (bool, error) {
	deleted := false
	err := s.store.Update(ctx, func(tx *sql.Tx) (err error) {
		deleted, err = s.DeleteInTx(ctx, tx, entity, id, source, nullifyReferences)
		return err
	})
	return deleted && err == nil, err
}

// DeleteInTx is DeleteRecord within the caller's transaction.
func (s *Service) DeleteInTx(ctx context.Context, tx *sql.Tx, entity, id, source string, nullifyReferences bool) (bool, error) {
	old, found, err := readRow(ctx, tx, entity, id)
	if err != nil || !found {
		return false, err
	}
	change := Change{Op: "delete", Entity: entity, ID: id, Old: old.Fields, Source: source}
	if err := s.runBefore(ctx, tx, &change); err != nil {
		return false, err
	}
	references, err := findRecordReferencesInTransaction(ctx, tx, entity, id)
	if err != nil {
		return false, err
	}
	inboundReferences := []RecordReference{}
	for _, reference := range references {
		if reference.Entity == entity && reference.ID == id {
			continue
		}
		inboundReferences = append(inboundReferences, reference)
	}
	if len(inboundReferences) > 0 && !nullifyReferences {
		return false, deleteProtectionError(entity, id, inboundReferences)
	}
	for _, reference := range inboundReferences {
		referencingRecord, found, err := readRow(ctx, tx, reference.Entity, reference.ID)
		if err != nil {
			return false, err
		}
		if !found {
			continue
		}
		nulledFields := make(map[string]any, len(referencingRecord.Fields))
		for key, value := range referencingRecord.Fields {
			nulledFields[key] = value
		}
		delete(nulledFields, reference.Field)
		if _, err := s.putRecordInTransaction(ctx, tx, reference.Entity, reference.ID, nulledFields, "delete-nullify"); err != nil {
			return false, err
		}
	}
	table, err := rstore.TableName(entity)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM "`+table+`" WHERE id = ?`, id); err != nil {
		return false, err
	}
	if err := appendEvent(ctx, tx, s.now().UTC(), Event{
		Op: "delete", Entity: entity, ID: id, Version: old.Version, Source: source,
	}); err != nil {
		return false, err
	}
	if err := s.runAfter(ctx, tx, change); err != nil {
		return false, err
	}
	return true, nil
}

// RegisterIndex declares a field index and creates it as a real SQLite
// index. Declared schema fields index their column; undeclared fields index
// the JSON extraction out of the overflow column. Returns the number of
// rows carrying the field.
func (s *Service) RegisterIndex(ctx context.Context, entity, field string) (int, error) {
	indexedRows := 0
	err := s.store.Update(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO field_indexes (entity, field) VALUES (?, ?)`, entity, field); err != nil {
			return err
		}
		schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
		if err != nil {
			return err
		}
		_, declared := schema.Fields[field]
		declared = declared && hasSchema
		if err := rstore.EnsureTable(ctx, tx, entity); err != nil {
			return err
		}
		if declared {
			spec := schema.Fields[field]
			if err := rstore.EnsureColumn(ctx, tx, entity, field, spec.Type); err != nil {
				return err
			}
		}
		if err := rstore.EnsureIndex(ctx, tx, entity, field, declared); err != nil {
			return err
		}
		table, err := rstore.TableName(entity)
		if err != nil {
			return err
		}
		column, err := rstore.ColumnName(field)
		if err != nil {
			return err
		}
		target := `"` + column + `"`
		if !declared {
			target = `json_extract(_extra, '$.` + field + `')`
		}
		return tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM "`+table+`" WHERE `+target+` IS NOT NULL`).Scan(&indexedRows)
	})
	return indexedRows, err
}

func (s *Service) IndexLookup(ctx context.Context, entity, field string, value any, limit int) ([]Record, error) {
	var out []Record
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		table, err := rstore.TableName(entity)
		if err != nil {
			return err
		}
		column, err := rstore.ColumnName(field)
		if err != nil {
			return err
		}
		schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
		if err != nil {
			return err
		}
		spec, declared := schema.Fields[field]
		declared = declared && hasSchema
		var converted any
		if declared {
			converted, err = convertValueForColumn(spec, value)
			if err != nil {
				return fmt.Errorf("lookup value for %s: %w", field, err)
			}
		} else {
			encoded, err := json.Marshal(value)
			if err != nil {
				return fmt.Errorf("lookup value not encodable: %w", err)
			}
			var decoded any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				return err
			}
			converted = decoded
		}
		target := `"` + column + `"`
		if !declared {
			target = `json_extract(_extra, '$.` + field + `')`
		}
		query := `SELECT * FROM "` + table + `" WHERE ` + target + ` = ? ORDER BY id`
		if limit > 0 {
			query += fmt.Sprintf(` LIMIT %d`, limit)
		}
		rows, err := scanRows(ctx, tx, query, []any{converted})
		if isMissingTable(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, row := range rows {
			rec, err := recordFromRow(ctx, tx, entity, row)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return nil
	})
	return out, err
}

func scanEventRow(rows *sql.Rows) (Event, error) {
	var ev Event
	var at, source string
	var changedText, fieldsText sql.NullString
	var seq, version int64
	if err := rows.Scan(&seq, &at, &ev.Op, &ev.Entity, &ev.ID, &version, &source, &changedText, &fieldsText); err != nil {
		return Event{}, err
	}
	ev.Seq = uint64(seq)
	ev.Version = uint64(version)
	ev.Source = source
	if parsed, err := parseRFC3339(at); err == nil {
		ev.At = parsed
	}
	if changedText.Valid {
		if err := json.Unmarshal([]byte(changedText.String), &ev.Changed); err != nil {
			return Event{}, fmt.Errorf("corrupt event changed at seq %d: %w", seq, err)
		}
	}
	if fieldsText.Valid {
		if err := json.Unmarshal([]byte(fieldsText.String), &ev.Fields); err != nil {
			return Event{}, fmt.Errorf("corrupt event fields at seq %d: %w", seq, err)
		}
	}
	return ev, nil
}

func changedFieldNames(oldFields, newFields map[string]any) []string {
	var changed []string
	for key, newValue := range newFields {
		if isSystemField(key) {
			continue
		}
		oldValue, present := oldFields[key]
		if !present {
			changed = append(changed, key)
			continue
		}
		oldJSON, oldErr := json.Marshal(oldValue)
		newJSON, newErr := json.Marshal(newValue)
		if oldErr != nil || newErr != nil || string(oldJSON) != string(newJSON) {
			changed = append(changed, key)
		}
	}
	for key := range oldFields {
		if isSystemField(key) {
			continue
		}
		if _, present := newFields[key]; !present {
			changed = append(changed, key)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	sort.Strings(changed)
	return changed
}

func appendEvent(ctx context.Context, tx *sql.Tx, at time.Time, ev Event) error {
	var maxSeq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&maxSeq); err != nil {
		return err
	}
	seq := uint64(maxSeq) + 1
	ev.Seq = seq
	ev.At = at
	var changedText, fieldsText any
	if len(ev.Changed) > 0 {
		encoded, err := json.Marshal(ev.Changed)
		if err != nil {
			return err
		}
		changedText = string(encoded)
	}
	if len(ev.Fields) > 0 {
		encoded, err := json.Marshal(ev.Fields)
		if err != nil {
			return err
		}
		fieldsText = string(encoded)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (seq, at, op, entity, id, version, source, changed, fields) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		int64(seq), at.UTC().Format(time.RFC3339Nano), ev.Op, ev.Entity, ev.ID, int64(ev.Version), ev.Source,
		changedText, fieldsText); err != nil {
		return err
	}
	return indexEventForTimeline(ctx, tx, ev)
}

func indexedFields(ctx context.Context, tx *sql.Tx, entity string) ([]string, error) {
	var fields []string
	rows, err := tx.QueryContext(ctx, `SELECT field FROM field_indexes WHERE entity = ? ORDER BY field`, entity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var field string
		if err := rows.Scan(&field); err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	return fields, rows.Err()
}
