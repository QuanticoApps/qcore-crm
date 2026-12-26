package recordops

import (
	"context"
	"crypto/rand"
	"database/sql"
	"maps"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

const source = "api"

// input turns a request body into a patch; a nil value clears the field and
// undeclared keys are dropped.
func (o object) input(body map[string]any) map[string]any {
	patch := map[string]any{}
	for name, value := range body {
		switch name {
		case "id", "version", "created_at", "created_by", "updated_at", "updated_by":
			continue
		}
		spec, declared := o.schema.Fields[name]
		if !declared {
			continue
		}
		if value == "" && spec.Type != "string" && spec.Type != "varchar" && spec.Type != "text" {
			value = nil
		}
		patch[name] = value
	}
	return patch
}

func newID(entity string) string {
	prefix := (entity + "xxxx")[:4]
	return prefix + strings.ToLower(rand.Text()[:12])
}

func linkName(field string) string { return strings.TrimSuffix(field, "_id") + "_name" }

// apply writes patch over the record inside tx. A missing record is created
// when create is true and refused otherwise. It returns the previous fields.
func apply(ctx context.Context, tx *sql.Tx, t *platform.Tenant, o object, id string, patch map[string]any, create bool) (records.Record, map[string]any, error) {
	old, found, err := records.GetInTx(ctx, tx, o.name, id)
	if err != nil {
		return records.Record{}, nil, err
	}
	if !found && !create {
		return records.Record{}, nil, platform.NotFound("record not found")
	}
	fields := map[string]any{}
	maps.Copy(fields, old.Fields)
	for name, spec := range o.schema.Fields {
		// Core adds the linked name on read; storing it back would go stale.
		if _, linked := fields[name]; linked && spec.Type == "link" {
			delete(fields, linkName(name))
		}
	}
	for key, value := range patch {
		if value == nil {
			delete(fields, key)
		} else {
			fields[key] = value
		}
	}
	record, err := t.Records.PutInTx(ctx, tx, o.name, id, fields, source)
	return record, old.Fields, clientError(err)
}

// save is apply in its own transaction. id "" creates.
func save(ctx context.Context, t *platform.Tenant, o object, id string, patch map[string]any) (record records.Record, old map[string]any, err error) {
	create := id == ""
	if create {
		id = newID(o.name)
	}
	err = t.DB.Update(ctx, func(tx *sql.Tx) error {
		record, old, err = apply(ctx, tx, t, o, id, patch, create)
		return err
	})
	return record, old, err
}

func body(r *platform.Request) (map[string]any, error) {
	var fields map[string]any
	if err := r.Decode(&fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, platform.BadRequest("body must be a JSON object")
	}
	return fields, nil
}

func create(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	fields, err := body(r)
	if err != nil {
		return nil, err
	}
	record, _, err := save(r.Context(), r.Tenant, o, "", o.input(fields))
	if err != nil {
		return nil, err
	}
	return platform.Status{Code: 201, Body: record}, nil
}

func update(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	fields, err := body(r)
	if err != nil {
		return nil, err
	}
	record, _, err := save(r.Context(), r.Tenant, o, r.PathValue("id"), o.input(fields))
	return record, err
}

func remove(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	// A delete never fails on references; the store clears them instead.
	found, err := r.Tenant.Records.DeleteRecord(r.Context(), o.name, r.PathValue("id"), source, true)
	if err != nil {
		return nil, clientError(err)
	}
	if !found {
		return nil, platform.NotFound("record not found")
	}
	return platform.Status{Code: 204}, nil
}
