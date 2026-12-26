// Package recordops is record lists and writes for the objects in the catalog,
// and the emails linked to a record.
package recordops

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

type module struct{ app *platform.App }

// Register adds the module to the app.
func Register(app *platform.App) {
	m := &module{app: app}
	app.Hook(func(*platform.Tenant) records.Hook { return hook{} })

	handle := func(method, path string, handler platform.Handler) {
		app.Handle(method, path, platform.SignedIn, handler)
	}
	handle("GET", "/data/{entity}/records", list)
	handle("POST", "/data/{entity}/records", create)
	handle("GET", "/data/{entity}/records/{id}", get)
	handle("PATCH", "/data/{entity}/records/{id}", update)
	handle("DELETE", "/data/{entity}/records/{id}", remove)
	handle("GET", "/data/{entity}/records/{id}/emails", emails)

	app.OnSetup(indexStandard)
	app.TenantTables(`CREATE TABLE IF NOT EXISTS m_recordops_samples (id INTEGER PRIMARY KEY)`)
	app.OnSetup(offerSamples)
	handle("POST", "/setup/crm", m.setupCRM)
}

// object is one record type with its declared fields.
type object struct {
	name   string
	schema records.EntitySchema
}

func (o object) has(field string) bool { _, ok := o.schema.Fields[field]; return ok }

// entity loads the {entity} path value. Only objects in the catalog are
// reachable; anything else the store holds (such as mail) answers 404.
func entity(r *platform.Request) (object, error) {
	o := object{name: r.PathValue("entity")}
	known := false
	err := r.Tenant.DB.View(r.Context(), func(tx *sql.Tx) (err error) {
		_, known, err = objects.Fields(r.Context(), tx, o.name)
		return err
	})
	if err != nil {
		return o, err
	}
	schema, found, err := r.Tenant.Records.GetEntitySchema(r.Context(), o.name)
	if err != nil {
		return o, err
	}
	if !known || !found {
		return o, platform.NotFound("object not found")
	}
	o.schema = schema
	return o, nil
}

// clientError gives core's refusals a status; unmapped they would be 500s.
func clientError(err error) error {
	switch {
	case errors.Is(err, records.ErrRelationViolation):
		return platform.BadRequest("%v", err)
	case errors.Is(err, records.ErrDeleteProtected):
		return platform.Conflict("%v", err)
	}
	return err
}

// errRollback ends a transaction without keeping its writes.
var errRollback = errors.New("rollback")

// readTx runs fn and always rolls back, so nothing in it can be kept.
func readTx(ctx context.Context, t *platform.Tenant, fn func(*sql.Tx) error) error {
	err := t.DB.View(ctx, func(tx *sql.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		return errRollback
	})
	if errors.Is(err, errRollback) {
		return nil
	}
	return err
}
