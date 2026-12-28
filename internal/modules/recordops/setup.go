package recordops

import (
	"context"

	"github.com/fastcrm/qcore/internal/platform"
)

// The objects module defines the standard objects' fields; these are the
// indexes and relations record operations need on them.
var standardPacks = []struct {
	entity    string
	indexes   []string
	relations map[string]string // field -> target entity
}{
	{"accounts", []string{"name", "domain", "parent_id"}, map[string]string{"parent_id": "accounts"}},
	{"contacts", []string{"email", "phone", "first_name", "last_name", "account_id"}, map[string]string{"account_id": "accounts"}},
	{"tasks", []string{"type", "due_date", "account_id", "contact_id"}, map[string]string{"account_id": "accounts", "contact_id": "contacts"}},
}

// indexStandard runs after the objects module has installed the schemas.
func indexStandard(ctx context.Context, t *platform.Tenant) error {
	for _, p := range standardPacks {
		if _, found, err := t.Records.GetEntitySchema(ctx, p.entity); err != nil || !found {
			return err
		}
		for _, field := range p.indexes {
			if _, err := t.Records.RegisterIndex(ctx, p.entity, field); err != nil {
				return err
			}
		}
		for field, target := range p.relations {
			if err := t.Records.RegisterRelation(ctx, p.entity, field, target); err != nil {
				return platform.Conflict("installing %s: %v", p.entity, err)
			}
		}
	}
	return nil
}

// setupCRM installs the standard CRM and reports the fields it added. Running
// it again only adds what is missing.
func (m *module) setupCRM(r *platform.Request) (any, error) {
	count := func() (map[string]int, error) {
		out := map[string]int{}
		for _, p := range standardPacks {
			schema, _, err := r.Tenant.Records.GetEntitySchema(r.Context(), p.entity)
			if err != nil {
				return nil, err
			}
			out[p.entity] = len(schema.Fields)
		}
		return out, nil
	}
	before, err := count()
	if err != nil {
		return nil, err
	}
	if err := m.app.Setup(r.Context(), r.Tenant); err != nil {
		return nil, err
	}
	added, err := count()
	if err != nil {
		return nil, err
	}
	for entity := range added {
		added[entity] -= before[entity]
	}
	return map[string]any{"fields_added": added}, nil
}
