package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/rstore"
)

// Schemas live in the schemas table. Registering a schema generates real
// columns on the entity table (ALTER TABLE ADD COLUMN), and every later write
// keeps them current. Schemas are permissive: declared fields are
// type-checked and required fields enforced; undeclared fields overflow into
// the _extra JSON column untouched.

// FieldSchema declares one field's type plus constraint parameters.
type FieldSchema struct {
	Type       string   `json:"type"`
	Required   bool     `json:"required,omitempty"`
	MaxLength  *int     `json:"max_length,omitempty"`
	Min        *float64 `json:"min,omitempty"`
	Max        *float64 `json:"max,omitempty"`
	Pattern    string   `json:"pattern,omitempty"`
	Options    []string `json:"options,omitempty"`
	LinkEntity string   `json:"link_entity,omitempty"`
}

type EntitySchema struct {
	Entity string                 `json:"entity"`
	Fields map[string]FieldSchema `json:"fields"`
}

type SchemaViolation struct {
	Entity  string   `json:"entity"`
	Message string   `json:"message"`
	Fields  []string `json:"fields"`
}

func (v *SchemaViolation) Error() string {
	return fmt.Sprintf("schema violation on %s: %s", v.Entity, v.Message)
}

var fieldTypes = map[string]bool{
	"string": true, "varchar": true, "text": true, "email": true, "phone": true,
	"url": true, "date": true, "datetime": true,
	"number": true, "int": true, "float": true, "currency": true,
	"bool": true,
	"enum": true, "multiEnum": true, "link": true, "linkMultiple": true,
	"address": true, "rollup": true, "textBlock": true, "stream": true,
}

var (
	emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	phonePattern = regexp.MustCompile(`^[+()\-.\d\s]+$`)
)

func (s *Service) RegisterEntitySchema(ctx context.Context, schema EntitySchema) error {
	if schema.Entity == "" {
		return fmt.Errorf("schema entity must be non-empty")
	}
	for name, field := range schema.Fields {
		if !fieldTypes[field.Type] {
			return fmt.Errorf("field %q: unknown type %q", name, field.Type)
		}
		switch field.Type {
		case "enum", "multiEnum":
			if len(field.Options) == 0 {
				return fmt.Errorf("field %q: %s requires options", name, field.Type)
			}
		case "link", "linkMultiple":
			if field.LinkEntity == "" {
				return fmt.Errorf("field %q: %s requires link_entity", name, field.Type)
			}
		}
		if field.Pattern != "" {
			if _, err := regexp.Compile(field.Pattern); err != nil {
				return fmt.Errorf("field %q: bad pattern: %w", name, err)
			}
		}
	}
	if _, err := rstore.TableName(schema.Entity); err != nil {
		return err
	}
	for name := range schema.Fields {
		if _, err := rstore.ColumnName(name); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	encoded, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("encoding schema: %w", err)
	}
	return s.store.Update(ctx, func(tx *sql.Tx) error {
		if err := rstore.EnsureTable(ctx, tx, schema.Entity); err != nil {
			return err
		}
		for name, field := range schema.Fields {
			if err := rstore.EnsureColumn(ctx, tx, schema.Entity, name, field.Type); err != nil {
				return err
			}
			if field.Type == "link" {
				if err := rstore.EnsureColumn(ctx, tx, schema.Entity, linkNameField(name), "string"); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO schemas (entity, schema_json) VALUES (?, ?)`, schema.Entity, string(encoded))
		return err
	})
}

func loadSchemaInTransaction(ctx context.Context, tx *sql.Tx, entity string) (EntitySchema, bool, error) {
	var schema EntitySchema
	var encoded string
	err := tx.QueryRowContext(ctx, `SELECT schema_json FROM schemas WHERE entity = ?`, entity).Scan(&encoded)
	if err == sql.ErrNoRows {
		return schema, false, nil
	}
	if err != nil {
		return schema, false, err
	}
	if err := json.Unmarshal([]byte(encoded), &schema); err != nil {
		return schema, false, fmt.Errorf("corrupt schema for %s: %w", entity, err)
	}
	return schema, true, nil
}

func (s *Service) GetEntitySchema(ctx context.Context, entity string) (EntitySchema, bool, error) {
	var schema EntitySchema
	found := false
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		var err error
		schema, found, err = loadSchemaInTransaction(ctx, tx, entity)
		return err
	})
	return schema, found, err
}

func (s *Service) ListEntitySchemas(ctx context.Context) ([]EntitySchema, error) {
	var schemas []EntitySchema
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT schema_json FROM schemas ORDER BY entity`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var encoded string
			if err := rows.Scan(&encoded); err != nil {
				return err
			}
			var schema EntitySchema
			if err := json.Unmarshal([]byte(encoded), &schema); err != nil {
				return fmt.Errorf("corrupt schema: %w", err)
			}
			schemas = append(schemas, schema)
		}
		return rows.Err()
	})
	return schemas, err
}

// validateFieldsAgainstSchema enforces declared field types, constraints and
// required presence against the final merged field set. Returns nil when no
// schema is registered for the entity.
// A web address being set is stored with https:// when typed without one; one
// the row already held (in old) is not judged again.
func validateFieldsAgainstSchema(schema EntitySchema, fields, old map[string]any) error {
	var missing, wrongType []string
	for name, spec := range schema.Fields {
		value, present := fields[name]
		if !present || value == nil {
			if spec.Required {
				missing = append(missing, name)
			}
			continue
		}
		if text, isText := value.(string); spec.Type == "url" && isText && strings.TrimSpace(text) != "" && old[name] != value {
			address, ok := WebAddress(text)
			if !ok {
				return notWebAddress(name, text)
			}
			fields[name], value = address, address
		}
		if !fieldValid(spec, value) {
			wrongType = append(wrongType, name)
		}
	}
	switch {
	case len(missing) > 0:
		return &SchemaViolation{Entity: schema.Entity, Message: "missing required fields", Fields: missing}
	case len(wrongType) > 0:
		return &SchemaViolation{Entity: schema.Entity, Message: "wrong field type", Fields: wrongType}
	}
	return nil
}

func fieldValid(spec FieldSchema, value any) bool {
	switch spec.Type {
	case "string", "varchar", "text", "email", "phone", "url", "date", "datetime":
		text, ok := value.(string)
		if !ok || !stringConstraintValid(spec, text) {
			return false
		}
		switch spec.Type {
		case "email":
			return emailPattern.MatchString(text)
		case "phone":
			return text != "" && phonePattern.MatchString(text)
		case "url":
			parsed, err := url.Parse(text)
			return err == nil && parsed.Scheme != "" && parsed.Host != ""
		case "date":
			_, err := time.Parse("2006-01-02", text)
			return err == nil
		case "datetime":
			_, err := time.Parse(time.RFC3339, text)
			return err == nil
		}
		return true
	case "number", "float", "currency":
		num, ok := numberValue(value)
		return ok && (spec.Min == nil || num >= *spec.Min) && (spec.Max == nil || num <= *spec.Max)
	case "int":
		num, ok := numberValue(value)
		return ok && num == math.Trunc(num) &&
			(spec.Min == nil || num >= *spec.Min) && (spec.Max == nil || num <= *spec.Max)
	case "bool":
		_, ok := value.(bool)
		return ok
	case "enum":
		text, ok := value.(string)
		return ok && optionAllowed(spec.Options, text)
	case "multiEnum":
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			text, ok := item.(string)
			if !ok || !optionAllowed(spec.Options, text) {
				return false
			}
		}
		return true
	case "link":
		_, ok := value.(string)
		return ok
	case "linkMultiple":
		items, ok := value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	case "address":
		_, ok := value.(map[string]any)
		return ok
	case "rollup", "textBlock", "stream":
		return true
	}
	return false
}

func stringConstraintValid(spec FieldSchema, text string) bool {
	if spec.MaxLength != nil && len(text) > *spec.MaxLength {
		return false
	}
	if spec.Pattern != "" {
		matched, err := regexp.MatchString(spec.Pattern, text)
		if err != nil || !matched {
			return false
		}
	}
	return true
}

func optionAllowed(options []string, value string) bool {
	for _, option := range options {
		if option == value {
			return true
		}
	}
	return false
}

func numberValue(value any) (float64, bool) {
	switch num := value.(type) {
	case float64:
		return num, true
	case float32:
		return float64(num), true
	case int:
		return float64(num), true
	case int32:
		return float64(num), true
	case int64:
		return float64(num), true
	case json.Number:
		parsed, err := num.Float64()
		return parsed, err == nil
	}
	return 0, false
}
