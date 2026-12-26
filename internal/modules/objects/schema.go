package objects

import (
	"context"
	"slices"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/rstore"
)

// schemaType is the core type a definition is stored as.
func schemaType(f Field, known []string) string {
	if f.Type == "enum" && len(known) == 0 {
		return "string"
	}
	return f.Type
}

// merge puts definitions into a schema. Fields it already has and no
// definition names are kept; deleting a field erases it from the schema itself.
// Options only grow, so records holding a retired option stay writable.
// seen holds option values found in existing records.
func merge(schema records.EntitySchema, fields []Field, seen map[string][]string) records.EntitySchema {
	if schema.Fields == nil {
		schema.Fields = map[string]records.FieldSchema{}
	}
	for _, f := range fields {
		if isSystem(f.Name) {
			continue
		}
		var known []string
		if f.Type == "enum" {
			for _, option := range slices.Concat(f.Options, schema.Fields[f.Name].Options, seen[f.Name]) {
				if !slices.Contains(known, option) {
					known = append(known, option)
				}
			}
		}
		spec := records.FieldSchema{Type: schemaType(f, known)}
		if spec.Type == "enum" {
			spec.Options = known
		}
		if spec.Type == "link" {
			spec.LinkEntity = f.LinkEntity
		}
		schema.Fields[f.Name] = spec
	}
	return schema
}

func isSystem(name string) bool {
	switch name {
	case "id", "version", "created_at", "created_by", "updated_at", "updated_by":
		return true
	}
	return false
}

func currentSchema(ctx context.Context, t *platform.Tenant, entity string) (records.EntitySchema, error) {
	schema, found, err := t.Records.GetEntitySchema(ctx, entity)
	if !found {
		schema = records.EntitySchema{Entity: entity}
	}
	return schema, err
}

// existingData refuses a definition the stored records could not live with,
// and returns the option values they already hold.
func existingData(ctx context.Context, t *platform.Tenant, f Field) ([]string, error) {
	schema, err := currentSchema(ctx, t, f.Entity)
	if err != nil {
		return nil, err
	}
	if isSystem(f.Name) {
		return nil, nil
	}
	kind := schemaType(f, f.Options)
	if old, used := schema.Fields[f.Name]; used && rstore.FieldColumnType(old.Type) != rstore.FieldColumnType(kind) {
		return nil, platform.Conflict("%q already stores %s values; choose another name", f.Name, old.Type)
	}
	rows, err := t.Records.ScanRecords(ctx, f.Entity, "", 0)
	if err != nil {
		return nil, err
	}
	var seen []string
	for _, row := range rows {
		value := row.Fields[f.Name]
		if value == nil || (value == "" && !textual(kind)) {
			continue
		}
		if !fits(kind, value) {
			return nil, platform.Conflict("record %s holds a %q value that is not a valid %s", row.ID, f.Name, f.Type)
		}
		if text, ok := value.(string); ok && f.Type == "enum" {
			seen = append(seen, text)
		}
	}
	return seen, nil
}

func register(ctx context.Context, t *platform.Tenant, entity string, fields []Field, seen map[string][]string) error {
	schema, err := currentSchema(ctx, t, entity)
	if err != nil {
		return err
	}
	if err := t.Records.RegisterEntitySchema(ctx, merge(schema, fields, seen)); err != nil {
		return platform.BadRequest("%v", err)
	}
	return nil
}
