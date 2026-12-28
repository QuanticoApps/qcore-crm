// Package objects is the object catalog and field definitions: the standard
// accounts, contacts and tasks, custom objects, and the fields on each.
//
// Definitions live in m_objects_ tables. Every change is mirrored into the
// core entity schema (column types only); required, options, limits and
// defaults are enforced by a record hook, so records written before a change
// stay writable.
package objects

import (
	"context"
	"database/sql"
	"sync"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

type module struct {
	app *platform.App
	// writes serializes definition changes: each one reads definitions and
	// the schema, then writes both.
	writes sync.Mutex
}

// Register adds the module to the app.
func Register(app *platform.App) {
	m := &module{app: app}
	app.TenantTables(
		`CREATE TABLE IF NOT EXISTS m_objects_entities (name TEXT PRIMARY KEY, data TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS m_objects_fields (entity TEXT NOT NULL, name TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY (entity, name))`,
	)
	app.OnSetup(m.markEarlier)
	app.OnSetup(m.install)
	app.Once("task statuses", carryTasks)
	app.Once("email fields on tasks", placeEmailFields)
	app.Hook(func(*platform.Tenant) records.Hook { return hook{} })

	handle := func(method, path string, handler platform.Handler) {
		app.Handle(method, path, platform.SignedIn, handler)
	}
	handle("GET", "/metadata/objects", m.listObjects)
	handle("GET", "/metadata/objects/{entity}/fields", m.listFields)
	handle("POST", "/admin/objects", m.createObject)
	handle("DELETE", "/admin/objects/{entity}", m.deleteObject)
	handle("POST", "/admin/objects/{entity}/fields", m.createField)
	handle("PATCH", "/admin/objects/{entity}/fields/{field}", m.updateField)
	handle("DELETE", "/admin/objects/{entity}/fields/{field}", m.deleteField)
}

// Fields returns an object's field definitions; ok is false when there is no
// such object.
func Fields(ctx context.Context, tx *sql.Tx, entity string) (fields []Field, ok bool, err error) {
	if _, ok, err = loadObject(ctx, tx, entity); err != nil || !ok {
		return nil, ok, err
	}
	fields, err = loadFields(ctx, tx, entity)
	return fields, true, err
}

func view(r *platform.Request, fn func(*sql.Tx) error) error {
	return r.Tenant.DB.View(r.Context(), fn)
}

func update(r *platform.Request, fn func(*sql.Tx) error) error {
	return r.Tenant.DB.Update(r.Context(), fn)
}
