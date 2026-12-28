package assistant

// tool is one thing an assistant can do. It can read and change rows and add to
// the set-up; deleting tabs, fields and rules is left to the screens and API.
type tool struct {
	name, about, method, path string
	query                     []string
	body                      string         // the argument sent as the request body
	arguments                 map[string]any // name to JSON schema
	required                  []string
}

func text(about string) map[string]any { return map[string]any{"type": "string", "description": about} }
func number(about string) map[string]any {
	return map[string]any{"type": "integer", "description": about}
}
func object(about string) map[string]any {
	return map[string]any{"type": "object", "description": about}
}

var (
	tab = text(`a tab's name from list_tabs, such as "contacts"`)
	id  = text("the row's id")

	datetimes = `a datetime is a day alone ("2026-12-31") or a time with its zone ("2026-12-31T17:00:00-05:00")`
)

var tools = []tool{
	{name: "list_tabs", about: "List the tabs (accounts, contacts, tasks and custom objects).",
		method: "GET", path: "/metadata/objects"},
	{name: "list_fields", about: "List a tab's fields. Read this before writing rows.",
		method: "GET", path: "/metadata/objects/{tab}/fields",
		arguments: map[string]any{"tab": tab}, required: []string{"tab"}},
	{name: "search_rows", about: "List or search a tab's rows. Every email is a row on tasks, of type Email.",
		method: "GET", path: "/data/{tab}/records", query: []string{"search", "filter", "not", "sort_by", "sort_dir", "page", "page_size"},
		arguments: map[string]any{"tab": tab, "search": text("words to look for"),
			"filter":  text(`only rows with this value, as field:value, such as "status:Open"`),
			"not":     text(`only rows without this value, as field:value. On tasks, "type:Email" leaves the emails out`),
			"sort_by": text("a field to sort by; the newest rows come first without it"), "sort_dir": text("asc or desc"),
			"page": number("from 1"), "page_size": number("rows per page, 20 by default")},
		required: []string{"tab"}},
	{name: "get_row", about: "Read one row.", method: "GET", path: "/data/{tab}/records/{id}",
		arguments: map[string]any{"tab": tab, "id": id}, required: []string{"tab", "id"}},
	{name: "create_row", about: "Add a row.", method: "POST", path: "/data/{tab}/records", body: "values",
		arguments: map[string]any{"tab": tab, "values": object("field name to value; " + datetimes)},
		required:  []string{"tab", "values"}},
	{name: "update_row", about: "Change some of a row's values.", method: "PATCH", path: "/data/{tab}/records/{id}", body: "values",
		arguments: map[string]any{"tab": tab, "id": id, "values": object("field name to new value; " + datetimes)},
		required:  []string{"tab", "id", "values"}},
	{name: "delete_row", about: "Delete a row. Ask the person first.", method: "DELETE", path: "/data/{tab}/records/{id}",
		arguments: map[string]any{"tab": tab, "id": id}, required: []string{"tab", "id"}},
	{name: "list_emails", about: "List the emails on an account or contact. An email's id is also its row's id on tasks.", method: "GET", path: "/data/{tab}/records/{id}/emails",
		arguments: map[string]any{"tab": tab, "id": id}, required: []string{"tab", "id"}},
	{name: "list_unfiled_emails", about: "List emails kept from people who match no contact or account, newest first. " +
		"person is their address, and same_person counts their unfiled emails. Adding a contact with that address files them all by itself.",
		method: "GET", path: "/emails/unfiled", query: []string{"search", "page", "page_size"},
		arguments: map[string]any{"search": text("part of a name, address, subject or preview"),
			"page": number("from 1"), "page_size": number("emails per page, 20 by default")}},
	{name: "attach_email", about: "File an email on a contact or account. It leaves wherever it was before.",
		method: "POST", path: "/emails/{id}/attach", body: "to",
		arguments: map[string]any{"id": text("the email's id"),
			"to": object(`{"contact_id":"…","account_id":"…","same_person":true}. Give one id or both; a contact brings its own account. same_person also files that person's other unfiled emails.`)},
		required: []string{"id", "to"}},
	{name: "create_tab", about: "Add a custom object. Its name comes back starting with c_; use that name from then on.", method: "POST", path: "/admin/objects", body: "object",
		arguments: map[string]any{"object": object(`{"name":"projects","label":"Project"}`)}, required: []string{"object"}},
	{name: "add_field", about: "Add a field to a tab. Its name comes back starting with c_; use that name from then on.", method: "POST", path: "/admin/objects/{tab}/fields", body: "field",
		arguments: map[string]any{"tab": tab, "field": object(`{"name":"budget","label":"Budget","type":"currency"}`)},
		required:  []string{"tab", "field"}},
	{name: "list_rules", about: "List a tab's validation rules.", method: "GET", path: "/admin/objects/{tab}/rules",
		arguments: map[string]any{"tab": tab}, required: []string{"tab"}},
	{name: "add_rule", about: "Add a validation rule to a tab.", method: "POST", path: "/admin/objects/{tab}/rules", body: "rule",
		arguments: map[string]any{"tab": tab, "rule": object(`{"name":"…","conditions":[{"field_name":"budget","operator":"GREATER_THAN","value":10000}],"actions":[{"type":"BLOCK_SAVE","error_message":"…"}]}`)},
		required:  []string{"tab", "rule"}},
	{name: "list_skipped", about: "List people a rule kept Gmail sync from adding.", method: "GET", path: "/google/skipped"},
	{name: "add_skipped", about: "Try adding a skipped person again.", method: "POST", path: "/google/skipped/{email}/add",
		arguments: map[string]any{"email": text("their address")}, required: []string{"email"}},
}

func list() []any {
	out := []any{}
	for _, t := range tools {
		properties, required := t.arguments, t.required
		if properties == nil {
			properties = map[string]any{}
		}
		if required == nil {
			required = []string{}
		}
		out = append(out, map[string]any{"name": t.name, "description": t.about,
			"inputSchema": map[string]any{"type": "object", "properties": properties, "required": required},
			"annotations": map[string]any{"readOnlyHint": t.method == "GET", "destructiveHint": t.method == "DELETE"}})
	}
	return out
}
