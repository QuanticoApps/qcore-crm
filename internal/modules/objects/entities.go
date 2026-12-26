package objects

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

func (m *module) listObjects(r *platform.Request) (any, error) {
	var out []Object
	err := view(r, func(tx *sql.Tx) error {
		var err error
		out, err = readAll[Object](r.Context(), tx,
			`SELECT data FROM m_objects_entities WHERE instr(name, '__del') = 0 ORDER BY name`)
		return err
	})
	return out, err
}

// requireObject loads a catalog entry or reports it missing.
func requireObject(r *platform.Request, tx *sql.Tx, name string) (Object, error) {
	object, found, err := loadObject(r.Context(), tx, name)
	if err == nil && !found {
		err = platform.NotFound("object not found")
	}
	return object, err
}

type objectInput struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	LabelPlural string `json:"label_plural"`
}

func newObject(in objectInput, custom bool) Object {
	if in.LabelPlural == "" {
		in.LabelPlural = pluralize(in.Label)
	}
	at := now()
	return Object{
		ID: newID(), Name: in.Name, Label: in.Label, LabelPlural: in.LabelPlural, IsCustom: custom,
		DisplayField: "name", SearchFields: []string{"name"}, CreatedAt: at, UpdatedAt: at,
	}
}

func systemField(entity, name, label, kind string, order int) Field {
	at := now()
	return Field{ID: newID(), Entity: entity, Name: name, Label: label, Type: kind, SortOrder: order,
		IsReadOnly: true, CreatedAt: at, UpdatedAt: at}
}

func (m *module) createObject(r *platform.Request) (any, error) {
	var in objectInput
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	if in.Name == "" || strings.TrimSpace(in.Label) == "" {
		return nil, platform.BadRequest("name and label are required")
	}
	in.Name = entityName(in.Name)
	if identifier.MatchString(in.Name) {
		in.Name = custom(in.Name)
	}
	if !identifier.MatchString(in.Name) || strings.Contains(in.Name, "__") {
		return nil, platform.BadRequest("name must be letters, digits and single underscores, starting with a letter")
	}
	m.writes.Lock()
	defer m.writes.Unlock()

	var taken bool
	err := view(r, func(tx *sql.Tx) (err error) {
		_, taken, err = loadObject(r.Context(), tx, in.Name)
		return err
	})
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, platform.Conflict("an object with this name already exists")
	}
	// An object removed before deleting erased may have left rows under this
	// name. A new object starts empty.
	if err := update(r, func(tx *sql.Tx) error { return m.erase(r.Context(), tx, in.Name, false) }); err != nil {
		return nil, err
	}
	object := newObject(in, true)
	fields := []Field{
		systemField(in.Name, "id", "ID", "varchar", 0),
		systemField(in.Name, "created_at", "Created At", "datetime", 98),
		systemField(in.Name, "updated_at", "Modified At", "datetime", 99),
	}
	name := systemField(in.Name, "name", "Name", "varchar", 1)
	name.IsReadOnly, name.IsRequired = false, true
	fields = append(fields, name)
	if err := register(r.Context(), r.Tenant, in.Name, fields, nil); err != nil {
		return nil, err
	}
	err = update(r, func(tx *sql.Tx) error {
		if err := saveObject(r.Context(), tx, object); err != nil {
			return err
		}
		for _, f := range fields {
			if err := saveField(r.Context(), tx, f); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = m.app.ObjectChanged(r.Context(), r.Tenant, platform.ObjectEvent{Name: object.Name})
	}
	return platform.Status{Code: 201, Body: object}, err
}

// deleteObject erases a custom object for good: its definitions, its rows and
// their history, and the links other objects hold to it. Its rules go when
// the watchers hear of it.
func (m *module) deleteObject(r *platform.Request) (any, error) {
	name, err := pathEntity(r)
	if err != nil {
		return nil, err
	}
	m.writes.Lock()
	defer m.writes.Unlock()
	err = update(r, func(tx *sql.Tx) error {
		object, err := requireObject(r, tx, name)
		if err != nil {
			return err
		}
		if !object.IsCustom {
			return platform.Forbidden("cannot delete a system object")
		}
		return m.erase(r.Context(), tx, name, true)
	})
	if err == nil {
		err = m.app.ObjectChanged(r.Context(), r.Tenant, platform.ObjectEvent{Name: name, Deleted: true})
	}
	return platform.Status{Code: 204}, err
}

// erase removes everything kept under an object's name: the object, any
// earlier one hidden under that name (objects once went under a __del name
// with their rows kept), the stored rows, and the link fields on other
// objects that point at it, with their values. A link field that something
// depends on, such as a rule, stops the erase when strict; otherwise that
// field is left as it is.
func (m *module) erase(ctx context.Context, tx *sql.Tx, name string, strict bool) error {
	all, err := readAll[Field](ctx, tx, `SELECT data FROM m_objects_fields`)
	if err != nil {
		return err
	}
	for _, f := range all {
		if f.Type != "link" || f.LinkEntity != name || f.Entity == name || strings.Contains(f.Entity, "__del") {
			continue
		}
		if err := m.app.FieldInUse(ctx, tx, f.Entity, f.Name); err != nil {
			if strict {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM m_objects_fields WHERE entity = ? AND name = ?`, f.Entity, f.Name); err != nil {
			return err
		}
		if err := records.EraseFieldInTx(ctx, tx, f.Entity, f.Name); err != nil {
			return err
		}
	}
	const own = `= ?1 OR substr(%[1]s, 1, length(?1) + 5) = ?1 || '__del'`
	for _, statement := range []string{
		`DELETE FROM m_objects_entities WHERE name ` + fmt.Sprintf(own, "name"),
		`DELETE FROM m_objects_fields WHERE entity ` + fmt.Sprintf(own, "entity"),
	} {
		if _, err := tx.ExecContext(ctx, statement, name); err != nil {
			return err
		}
	}
	return records.EraseEntityInTx(ctx, tx, name)
}
