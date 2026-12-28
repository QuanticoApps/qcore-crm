package recordops

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// param reads the first query parameter present.
func param(r *platform.Request, names ...string) string {
	for _, name := range names {
		if value := r.URL.Query().Get(name); value != "" {
			return value
		}
	}
	return ""
}

// searchFields lists where a text search looks; nil leaves it to core
// (name, else every text field).
func (o object) searchFields() []string {
	var wanted []string
	switch o.name {
	case "accounts":
		wanted = []string{"name", "email", "website"}
	case "contacts":
		wanted = []string{"name", "first_name", "last_name", "email"}
	case "tasks":
		wanted = []string{"name", mail.From, mail.To}
	}
	return slices.DeleteFunc(wanted, func(field string) bool { return !o.has(field) })
}

func (o object) sortable(field string) bool {
	switch field {
	case "id", "created_at", "updated_at", "created_by", "updated_by":
		return true
	}
	return o.has(field)
}

// filters reads every ?filter=field:value, and ?not=field:value for the rows
// that filter leaves out. Only the id and the object's own fields can be
// filtered on.
func (o object) filters(r *platform.Request) ([]records.Filter, error) {
	var out []records.Filter
	for _, kind := range []string{"filter", "not"} {
		for _, text := range r.URL.Query()[kind] {
			field, value, found := strings.Cut(text, ":")
			if !found || (field != "id" && !o.has(field)) {
				return nil, platform.BadRequest("%s must be field:value with a field of this object, not %q", kind, text)
			}
			out = append(out, records.Filter{Field: field, Value: value, Not: kind == "not"})
		}
	}
	return out, nil
}

// list reads ?search, ?filter and ?not (any number), ?on (the rows linked to a contact or account), ?sort_by, ?sort_dir, ?zone, ?page and ?page_size.
func list(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	// An unknown sort field falls back to newest first.
	sortBy := param(r, "sort_by")
	if !o.sortable(sortBy) {
		sortBy = ""
	}
	direction := strings.ToLower(param(r, "sort_dir"))
	if direction != "asc" {
		direction = "desc"
	}
	filters, err := o.filters(r)
	if err != nil {
		return nil, err
	}
	request := records.QueryRequest{
		Search: param(r, "search"), Filters: filters, SearchFields: o.searchFields(), SortBy: sortBy, SortDir: direction, Zone: param(r, "zone"),
		Page: max(r.Int("page", 1), 1), PageSize: r.Int("page_size", 20), HideArchived: true, On: param(r, "on"),
	}
	if o.name == mail.Entity {
		request.OnLists = []string{mail.Contacts} // an email is also on contacts its Contact does not name
	}
	ctx, t := r.Context(), r.Tenant
	result, err := t.Records.Query(ctx, o.name, request)
	if request.Search != "" && err != nil && strings.Contains(err.Error(), "declares no text fields") {
		request.Search = ""
		result, err = t.Records.Query(ctx, o.name, request)
	}
	if err != nil {
		return nil, platform.BadRequest("%v", err)
	}
	return result, decorate(ctx, t, o, result.Records)
}

// displayName is how a record reads in a lookup.
func displayName(record records.Record) string {
	text := func(field string) string { value, _ := record.Fields[field].(string); return value }
	for _, name := range []string{
		text("name"), strings.TrimSpace(text("first_name") + " " + text("last_name")),
		text("subject"), text("title"), text("email"),
	} {
		if name != "" {
			return name
		}
	}
	return record.ID
}

// decorate adds the current names of linked records.
func decorate(ctx context.Context, t *platform.Tenant, o object, list []records.Record) error {
	return readTx(ctx, t, func(tx *sql.Tx) error {
		cache := map[string]string{}
		for _, record := range list {
			for field, spec := range o.schema.Fields {
				id, _ := record.Fields[field].(string)
				if spec.Type != "link" || id == "" {
					continue
				}
				key := spec.LinkEntity + "/" + id
				if _, ok := cache[key]; !ok {
					target, found, err := records.GetInTx(ctx, tx, spec.LinkEntity, id)
					if err != nil {
						return err
					}
					if found {
						cache[key] = displayName(target)
					}
				}
				if cache[key] != "" {
					record.Fields[linkName(field)] = cache[key]
				}
			}
		}
		return nil
	})
}

func get(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	record, found, err := r.Tenant.Records.GetRecord(r.Context(), o.name, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, platform.NotFound("record not found")
	}
	return record, decorate(r.Context(), r.Tenant, o, []records.Record{record})
}

// names reports whether an email is on the record now.
func names(email records.Record, id string) bool {
	for _, value := range email.Fields {
		if list, ok := value.([]any); value == any(id) || ok && slices.Contains(list, any(id)) {
			return true
		}
	}
	return false
}

// emails lists the emails linked to a record, newest first.
func emails(r *platform.Request) (any, error) {
	o, err := entity(r)
	if err != nil {
		return nil, err
	}
	ctx, t := r.Context(), r.Tenant
	id := r.PathValue("id")
	if _, found, err := t.Records.GetRecord(ctx, o.name, id); err != nil || !found {
		if err == nil {
			err = platform.NotFound("record not found")
		}
		return nil, err
	}
	timeline, err := t.Records.GetTimeline(ctx, o.name, id, 0)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []records.Record{}
	for _, entry := range timeline {
		if entry.Entity != mail.Entity || seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		task, found, err := t.Records.GetRecord(ctx, entry.Entity, entry.ID)
		if err != nil {
			return nil, err
		}
		// The history also names records the email has since been moved off.
		if found && mail.Is(task.Fields) && names(task, id) {
			out = append(out, mail.View(task))
		}
	}
	at := func(record records.Record) string { value, _ := record.Fields["at"].(string); return value }
	slices.SortStableFunc(out, func(a, b records.Record) int { return strings.Compare(at(b), at(a)) })
	return map[string]any{"emails": out[:min(len(out), 100)]}, nil
}
