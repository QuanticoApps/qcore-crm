package objects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// entityFields reads definitions, including for entities that have none.
func entityFields(r *platform.Request, name string) ([]Field, error) {
	var fields []Field
	err := view(r, func(tx *sql.Tx) error {
		var err error
		fields, err = loadFields(r.Context(), tx, name)
		return err
	})
	return fields, err
}

// withLookupNames adds a read-only display-name field after every lookup, so
// layout and column pickers can offer it.
func withLookupNames(fields []Field) []Field {
	taken := map[string]bool{}
	for _, f := range fields {
		taken[f.Name] = true
	}
	out := []Field{}
	for _, f := range fields {
		out = append(out, f)
		if f.Type != "link" {
			continue
		}
		name := lookupNameField(f.Name)
		if taken[name] {
			continue
		}
		taken[name] = true
		label := strings.TrimSuffix(strings.TrimSuffix(f.Label, " Ids"), " Id")
		out = append(out, Field{Entity: f.Entity, Name: name, Label: label, Type: "text", IsReadOnly: true,
			IsCustom: f.IsCustom, IsVirtual: true, DerivedFrom: f.Name, SortOrder: f.SortOrder})
	}
	return out
}

func (m *module) listFields(r *platform.Request) (any, error) {
	name, err := pathEntity(r)
	if err != nil {
		return nil, err
	}
	fields, err := entityFields(r, name)
	return withLookupNames(fields), err
}

// findField returns the entity's definitions and the one named in the path.
func findField(r *platform.Request) ([]Field, int, error) {
	name, err := pathEntity(r)
	if err != nil {
		return nil, 0, err
	}
	fields, err := entityFields(r, name)
	if err != nil {
		return nil, 0, err
	}
	want := snake(r.PathValue("field"))
	at := slices.IndexFunc(fields, func(f Field) bool { return f.Name == want })
	if at < 0 {
		return nil, 0, platform.NotFound("field not found")
	}
	return fields, at, nil
}

// check normalizes a definition and refuses one that cannot work.
func check(f *Field) error {
	if strings.TrimSpace(f.Label) == "" {
		return platform.BadRequest("field label is required")
	}
	if !slices.Contains(fieldTypes, f.Type) {
		return platform.BadRequest("unknown field type %q", f.Type)
	}
	switch f.Type {
	case "enum":
		if f.IsCustom && len(f.Options) == 0 {
			return platform.BadRequest("options are required for %s fields", f.Type)
		}
	case "link":
		f.LinkEntity = entityName(f.LinkEntity)
		if !identifier.MatchString(f.LinkEntity) {
			return platform.BadRequest("link_entity is required for lookup fields")
		}
	}
	if f.MaxLength != nil && *f.MaxLength < 0 {
		return platform.BadRequest("max_length cannot be negative")
	}
	if f.MinValue != nil && f.MaxValue != nil && *f.MinValue > *f.MaxValue {
		return platform.BadRequest("min_value is above max_value")
	}
	if _, err := regexp.Compile(f.Pattern); err != nil {
		return platform.BadRequest("invalid pattern: %v", err)
	}
	if f.DefaultValue != "" {
		value, ok := parseValue(f.Type, string(f.DefaultValue))
		if ok && len(f.Options) > 0 {
			text, isText := value.(string)
			ok = isText && slices.Contains(f.Options, text)
		}
		if !ok {
			return platform.BadRequest("default_value %q is not valid for this field", f.DefaultValue)
		}
	}
	return nil
}

// clash finds a name that two columns would fight over.
func clash(f Field, others []Field) bool {
	derived := func(f Field) []string {
		if f.Type == "link" {
			return []string{f.Name, lookupNameField(f.Name)}
		}
		return []string{f.Name}
	}
	for _, other := range others {
		for _, name := range derived(other) {
			if slices.Contains(derived(f), name) {
				return true
			}
		}
	}
	return false
}

// define validates a definition against stored data, updates the schema and
// saves it. Only this field's schema entry changes. Callers hold m.writes.
func define(r *platform.Request, f *Field, creating bool) error {
	if err := check(f); err != nil {
		return err
	}
	seen, err := existingData(r.Context(), r.Tenant, *f)
	// An existing field whose stored values never fitted its type can still be
	// edited; it just stays untyped.
	var refused *platform.Error
	untyped := !creating && errors.As(err, &refused) && refused.Status == 409
	if err != nil && !untyped {
		return err
	}
	if !untyped {
		if err := register(r.Context(), r.Tenant, f.Entity, []Field{*f}, map[string][]string{f.Name: seen}); err != nil {
			return err
		}
	}
	return update(r, func(tx *sql.Tx) error { return saveField(r.Context(), tx, *f) })
}

func (m *module) createField(r *platform.Request) (any, error) {
	entity, err := pathEntity(r)
	if err != nil {
		return nil, err
	}
	var f Field
	if err := r.Decode(&f); err != nil {
		return nil, err
	}
	if f.Name == "" || f.Label == "" || f.Type == "" {
		return nil, platform.BadRequest("field name, label and type are required")
	}
	f.Name = snake(f.Name)
	if !identifier.MatchString(f.Name) {
		return nil, platform.BadRequest("field name must be letters, digits and underscores, starting with a letter")
	}
	if isSystem(f.Name) || f.Name == "modified_at" {
		return nil, platform.Conflict("%q is a system field", f.Name)
	}
	if f.Name = custom(f.Name); !identifier.MatchString(f.Name) {
		return nil, platform.BadRequest("field name is too long")
	}
	m.writes.Lock()
	defer m.writes.Unlock()
	var fields []Field
	err = view(r, func(tx *sql.Tx) error {
		if _, err := requireObject(r, tx, entity); err != nil {
			return err
		}
		fields, err = loadFields(r.Context(), tx, entity)
		return err
	})
	if err != nil {
		return nil, err
	}
	if clash(f, fields) {
		return nil, platform.Conflict("a field with this name already exists")
	}
	// A field removed before deleting erased may have left values under this
	// name. A new field starts empty.
	if err := update(r, func(tx *sql.Tx) error { return records.EraseFieldInTx(r.Context(), tx, entity, f.Name) }); err != nil {
		return nil, err
	}
	f.ID, f.Entity, f.IsCustom, f.IsVirtual, f.DerivedFrom = newID(), entity, true, false, ""
	f.CreatedAt, f.UpdatedAt, f.SortOrder = now(), now(), 1
	for _, other := range fields {
		// The two trailing timestamps stay last.
		if other.Name != "created_at" && other.Name != "updated_at" {
			f.SortOrder = max(f.SortOrder, other.SortOrder+1)
		}
	}
	if err := define(r, &f, true); err != nil {
		return nil, err
	}
	return platform.Status{Code: 201, Body: f}, nil
}

// Only these may change. Name, type and lookup target are fixed at creation.
var editable = []string{"label", "is_required", "default_value", "options",
	"max_length", "min_value", "max_value", "pattern", "sort_order"}

func (m *module) updateField(r *platform.Request) (any, error) {
	var patch map[string]json.RawMessage
	if err := r.Decode(&patch); err != nil {
		return nil, err
	}
	m.writes.Lock()
	defer m.writes.Unlock()
	fields, at, err := findField(r)
	if err != nil {
		return nil, err
	}
	current, err := json.Marshal(fields[at])
	if err != nil {
		return nil, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(current, &merged); err != nil {
		return nil, err
	}
	for _, key := range editable {
		// null clears a setting.
		if value, ok := patch[key]; ok && string(value) == "null" {
			delete(merged, key)
		} else if ok {
			merged[key] = value
		}
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	var f Field
	if err := json.Unmarshal(encoded, &f); err != nil {
		return nil, platform.BadRequest("invalid field: %v", err)
	}
	for _, choice := range keptChoices(f) {
		if !slices.Contains(f.Options, choice) {
			return nil, platform.BadRequest("%q is used by the CRM itself and cannot be taken out of %s", choice, f.Label)
		}
	}
	f.UpdatedAt = now()
	if err := define(r, &f, false); err != nil {
		return nil, err
	}
	return f, nil
}

// deleteField erases a field the person made, for good: the definition with
// its choices, and the values stored on every row and in their history. A
// field something depends on, such as a rule, is refused.
func (m *module) deleteField(r *platform.Request) (any, error) {
	m.writes.Lock()
	defer m.writes.Unlock()
	fields, at, err := findField(r)
	if err != nil {
		return nil, err
	}
	if !fields[at].IsCustom {
		return nil, platform.Forbidden("cannot delete a built-in field")
	}
	err = update(r, func(tx *sql.Tx) error {
		if err := m.app.FieldInUse(r.Context(), tx, fields[at].Entity, fields[at].Name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM m_objects_fields WHERE entity = ? AND name = ?`,
			fields[at].Entity, fields[at].Name); err != nil {
			return err
		}
		return records.EraseFieldInTx(r.Context(), tx, fields[at].Entity, fields[at].Name)
	})
	return platform.Status{Code: 204}, err
}
