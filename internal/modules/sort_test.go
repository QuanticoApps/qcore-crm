package modules_test

import (
	"strings"
	"testing"
)

// A list sorts by any of its fields, over every page, with empty values last.
func TestListsSortByAnyField(t *testing.T) {
	c := signUp(t)
	made := c.do("POST", c.base+"/admin/objects", map[string]any{"name": "jobs", "label": "Job"}, 201)["name"].(string)
	fields := c.base + "/admin/objects/" + made + "/fields"
	name := func(body map[string]any) string {
		return c.do("POST", fields, body, 201)["name"].(string)
	}
	qty := name(map[string]any{"name": "qty", "label": "Qty", "type": "float"})
	due := name(map[string]any{"name": "due", "label": "Due", "type": "date"})
	done := name(map[string]any{"name": "done", "label": "Done", "type": "bool"})
	tier := name(map[string]any{"name": "tier", "label": "Tier", "type": "enum", "options": []string{"Gold", "silver", "Bronze"}})
	owner := name(map[string]any{"name": "owner_id", "label": "Owner", "type": "link", "link_entity": "contacts"})

	contacts := c.base + "/data/contacts/records"
	zoe := c.do("POST", contacts, map[string]any{"first_name": "zoe", "last_name": "Zed"}, 201)["id"].(string)
	amy := c.do("POST", contacts, map[string]any{"first_name": "Amy", "last_name": "Ant"}, 201)["id"].(string)
	rows := c.base + "/data/" + made + "/records"
	c.do("POST", rows, map[string]any{"name": "banana", qty: 10, due: "2030-03-01", done: true, tier: "silver", owner: zoe}, 201)
	c.do("POST", rows, map[string]any{"name": "Apple", qty: 9, due: "2030-01-15", done: false, tier: "Gold", owner: amy}, 201)
	c.do("POST", rows, map[string]any{"name": "cherry", qty: 100, due: "2029-12-31", tier: "Bronze"}, 201)
	c.do("POST", rows, map[string]any{"name": "Empty"}, 201)

	order := func(query string) string {
		t.Helper()
		var names []string
		for _, row := range c.do("GET", rows+"?"+query, nil, 200)["records"].([]any) {
			names = append(names, row.(map[string]any)["fields"].(map[string]any)["name"].(string))
		}
		return strings.Join(names, " ")
	}
	for query, want := range map[string]string{
		"sort_by=name&sort_dir=asc":                                   "Apple banana cherry Empty", // capitals do not matter
		"sort_by=name&sort_dir=desc":                                  "Empty cherry banana Apple",
		"sort_by=" + qty + "&sort_dir=asc":                            "Apple banana cherry Empty", // 9, 10, 100: as numbers
		"sort_by=" + qty + "&sort_dir=desc":                           "cherry banana Apple Empty", // empty stays last
		"sort_by=" + due + "&sort_dir=asc":                            "cherry Apple banana Empty",
		"sort_by=" + due + "&sort_dir=desc":                           "banana Apple cherry Empty",
		"sort_by=" + tier + "&sort_dir=asc":                           "cherry Apple banana Empty", // Bronze, Gold, silver
		"sort_by=" + tier + "&sort_dir=desc":                          "banana Apple cherry Empty",
		"sort_by=" + owner + "&sort_dir=asc":                          "Apple banana", // Amy Ant, zoe Zed: by the name shown
		"sort_by=" + owner + "&sort_dir=desc":                         "banana Apple",
		"sort_by=" + done + "&sort_dir=desc":                          "banana",                    // the ticked one first
		"sort_by=created_at&sort_dir=asc":                             "banana Apple cherry Empty", // as made
		"sort_by=updated_at&sort_dir=desc":                            "Empty cherry Apple banana",
		"sort_by=name;drop&sort_dir=sideways":                         "Empty cherry Apple banana", // unknown: newest first
		"sort_by=name&sort_dir=asc&search=an":                         "banana",
		"sort_by=" + qty + "&sort_dir=desc&filter=" + done + ":false": "cherry Apple Empty",
	} {
		if got := order(query); !strings.HasPrefix(got, want) {
			t.Errorf("?%s = %s, want %s", query, got, want)
		}
	}
	// The sort runs over every page, not the rows of one.
	if got := order("sort_by=name&sort_dir=asc&page_size=2&page=2"); got != "cherry Empty" {
		t.Errorf("page 2 = %s", got)
	}
	// Who last changed a row sorts too; ties keep a steady order.
	if by := order("sort_by=updated_by&sort_dir=asc"); len(strings.Fields(by)) != 4 || by != order("sort_by=updated_by&sort_dir=asc") {
		t.Errorf("by who changed it = %s", by)
	}
	// Linked names: the two without an owner come last, either way.
	if got := order("sort_by=" + owner + "&sort_dir=desc"); !strings.HasSuffix(got, "cherry Empty") && !strings.HasSuffix(got, "Empty cherry") {
		t.Errorf("owner desc = %s", got)
	}
	// Built-in tasks sort by due date.
	first := c.do("GET", c.base+"/data/tasks/records?sort_by=due_date&sort_dir=asc", nil, 200)["records"].([]any)
	last := c.do("GET", c.base+"/data/tasks/records?sort_by=due_date&sort_dir=desc", nil, 200)["records"].([]any)
	date := func(row any) string {
		value, _ := row.(map[string]any)["fields"].(map[string]any)["due_date"].(string)
		return value
	}
	if len(first) < 2 || date(first[0]) > date(first[1]) || date(last[0]) < date(last[1]) || date(first[0]) == date(last[0]) {
		t.Errorf("tasks by due date: first %q then %q; reversed %q then %q", date(first[0]), date(first[1]), date(last[0]), date(last[1]))
	}
}

// A due date is a day, or a day and a time. Lists put both in order and find
// them by day, in the zone asked for.
func TestDueDatesMayHaveATime(t *testing.T) {
	c := signUp(t)
	tasks := c.base + "/data/tasks/records"
	for _, row := range c.do("GET", tasks, nil, 200)["records"].([]any) {
		c.do("DELETE", tasks+"/"+row.(map[string]any)["id"].(string), nil, 204)
	}
	ids := map[string]string{}
	for name, due := range map[string]string{
		"day": "2030-01-31", "evening": "2030-02-01T03:00:00Z", "offset": "2030-01-31T09:00:00-05:00", "next": "2030-02-01",
	} {
		task := c.do("POST", tasks, map[string]any{"name": name, "due_date": due}, 201)
		ids[name] = task["id"].(string)
		if got := task["fields"].(map[string]any)["due_date"]; got != due {
			t.Errorf("%s: sent %s, got %v", name, due, got)
		}
	}
	c.do("POST", tasks, map[string]any{"name": "none"}, 201)
	c.do("POST", tasks, map[string]any{"name": "bad", "due_date": "2030-01-31T09:00"}, 400) // no zone

	names := func(query string) string {
		t.Helper()
		var out []string
		for _, row := range c.do("GET", tasks+"?"+query, nil, 200)["records"].([]any) {
			out = append(out, row.(map[string]any)["fields"].(map[string]any)["name"].(string))
		}
		return strings.Join(out, " ")
	}
	const sort, eastern = "sort_by=due_date&sort_dir=asc", "&zone=America/New_York"
	for query, want := range map[string]string{
		sort:                                 "day offset next evening none", // UTC: the evening is on 1 February
		sort + eastern:                       "day offset evening next none",
		"sort_by=due_date" + eastern:         "next evening offset day none",
		sort + "&filter=due_date:2030-01-31": "day offset",
		sort + "&filter=due_date:2030-01-31" + eastern: "day offset evening",
		sort + "&filter=due_date:2030-02-01" + eastern: "next",
		"filter=due_date:2030-01-31T14:00:00Z":         "offset",
		"filter=due_date:":                             "none",
	} {
		if got := names(query); got != want {
			t.Errorf("?%s = %q, want %q", query, got, want)
		}
	}
	c.do("GET", tasks+"?zone=Mars/Olympus", nil, 400)
	c.do("GET", tasks+"?filter=due_date:soon", nil, 400)

	// A rule that names a day holds for a time on it, in the zone it was written in.
	c.do("POST", c.base+"/admin/objects/tasks/rules", map[string]any{"name": "closed",
		"conditions": []any{map[string]any{"field_name": "due_date", "operator": "EQUALS", "value": "2030-01-31", "zone": "America/New_York"}},
		"actions":    []any{map[string]any{"type": "BLOCK_SAVE", "error_message": "We are closed that day"}}}, 201)
	c.do("PATCH", tasks+"/"+ids["evening"], map[string]any{"status": "Completed"}, 422)
	c.do("PATCH", tasks+"/"+ids["day"], map[string]any{"status": "Completed"}, 422)
	c.do("PATCH", tasks+"/"+ids["next"], map[string]any{"status": "Completed"}, 200)
	c.do("PATCH", tasks+"/"+ids["evening"], map[string]any{"due_date": "2030-02-02"}, 200)
}
