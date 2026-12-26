package modules_test

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// stored returns every table of the CRM's database as text, so a test can
// look for anything left behind.
func stored(t *testing.T, dir string, c client) string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables []string
	names, err := db.Query(`SELECT name FROM sqlite_master WHERE type IN ('table', 'index')`)
	if err != nil {
		t.Fatal(err)
	}
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	names.Close()
	var out strings.Builder
	for _, table := range tables {
		out.WriteString("[" + table + "]\n")
		rows, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			continue // an index has no rows to read
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				t.Fatal(err)
			}
			for _, value := range values {
				if raw, ok := value.([]byte); ok {
					value = string(raw)
				}
				fmt.Fprintf(&out, "%v\t", value)
			}
			out.WriteString("\n")
		}
		rows.Close()
	}
	return out.String()
}

func TestDeletingAnObjectErasesItsData(t *testing.T) {
	c, dir := signUpIn(t)
	export := func() string {
		request := httptest.NewRequest("GET", c.base+"/export", nil)
		request.Header.Set("Authorization", "Bearer "+c.token)
		recorder := httptest.NewRecorder()
		c.handler.ServeHTTP(recorder, request)
		if recorder.Code != 200 {
			t.Fatalf("export: %d", recorder.Code)
		}
		return recorder.Body.String()
	}
	total := func(tab string) float64 {
		return c.do("GET", c.base+"/data/"+tab+"/records", nil, 200)["total"].(float64)
	}

	// An object with rows and a rule, a link to it from Tasks, and a deleted row.
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "zebras", "label": "Zebra"}, 201)
	c.do("POST", c.base+"/admin/objects/c_zebras/fields", map[string]any{"name": "stripes", "label": "Stripes", "type": "int"}, 201)
	c.do("POST", c.base+"/admin/objects/c_zebras/rules",
		map[string]any{"name": "Zebras are named", "actions": []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"name"}}}}, 201)
	c.do("POST", c.base+"/admin/objects/tasks/fields",
		map[string]any{"name": "zebra_id", "label": "Zebra", "type": "link", "link_entity": "c_zebras"}, 201)
	marty := c.do("POST", c.base+"/data/c_zebras/records", map[string]any{"name": "Marty Zebrowski", "c_stripes": 26}, 201)
	gone := c.do("POST", c.base+"/data/c_zebras/records", map[string]any{"name": "Zelda Zebrowski"}, 201)
	c.do("DELETE", c.base+"/data/c_zebras/records/"+gone["id"].(string), nil, 204)
	task := c.do("POST", c.base+"/data/tasks/records", map[string]any{"name": "Feed", "c_zebra_id": marty["id"]}, 201)
	one := c.base + "/data/tasks/records/" + task["id"].(string)
	if got := c.do("GET", one, nil, 200)["fields"].(map[string]any)["c_zebra_name"]; got != "Marty Zebrowski" {
		t.Fatalf("link name = %v", got)
	}
	tasks := total("tasks")
	if text := export(); !strings.Contains(text, "Marty Zebrowski") || !strings.Contains(text, "c_zebras") {
		t.Fatal("the export does not hold the object before the delete")
	}

	// A rule on another tab that uses the link stops the delete, and nothing is lost.
	blocker := c.do("POST", c.base+"/admin/objects/tasks/rules", map[string]any{"name": "Needs a zebra",
		"actions": []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"c_zebra_id"}}}}, 201)
	c.do("DELETE", c.base+"/admin/objects/c_zebras", nil, 409)
	if total("c_zebras") != 1 {
		t.Fatal("a refused delete lost rows")
	}
	c.do("DELETE", c.base+"/admin/objects/tasks/rules/"+blocker["id"].(string), nil, 204)

	c.do("DELETE", c.base+"/admin/objects/c_zebras", nil, 204)
	c.do("GET", c.base+"/data/c_zebras/records", nil, 404)
	for where, text := range map[string]string{"the database": stored(t, dir, c), "the export": export()} {
		for _, trace := range []string{"zebra", "Zebra", marty["id"].(string), gone["id"].(string)} {
			if at := strings.Index(text, trace); at >= 0 {
				t.Fatalf("%q is still in %s: ...%s...", trace, where, text[max(0, at-120):min(len(text), at+120)])
			}
		}
	}
	// The task that pointed at a zebra is kept, without the link.
	if total("tasks") != tasks {
		t.Fatalf("tasks went from %v to %v", tasks, total("tasks"))
	}
	fields := c.do("GET", one, nil, 200)["fields"].(map[string]any)
	if fields["name"] != "Feed" || fields["c_zebra_id"] != nil || fields["c_zebra_name"] != nil {
		t.Fatalf("the task reads %v", fields)
	}
	c.do("PATCH", one, map[string]any{"name": "Fed"}, 200)

	// The same name again starts empty, with no fields, rules or link of the old one.
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "zebras", "label": "Zebra"}, 201)
	if total("c_zebras") != 0 {
		t.Fatalf("a new object under the old name holds %v rows", total("c_zebras"))
	}
	if n := len(c.do("GET", c.base+"/admin/objects/c_zebras/rules", nil, 200)["rules"].([]any)); n != 0 {
		t.Fatalf("%d rules came back", n)
	}
	fresh := c.do("POST", c.base+"/data/c_zebras/records", map[string]any{"name": "New"}, 201)["fields"].(map[string]any)
	if _, has := fresh["c_stripes"]; has {
		t.Fatalf("the old field came back: %v", fresh)
	}
	c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Untouched"}, 201)
	c.do("DELETE", c.base+"/admin/objects/accounts", nil, 403)
}

// An object removed before deleting erased was only hidden, with its rows
// kept. Making the name again must not bring them back.
func TestAnObjectHiddenEarlierDoesNotComeBack(t *testing.T) {
	c, dir := signUpIn(t)
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "yaks", "label": "Yak"}, 201)
	c.do("POST", c.base+"/data/c_yaks/records", map[string]any{"name": "Yolanda Yakov"}, 201)
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	for _, hide := range []string{
		`UPDATE m_objects_entities SET name = 'c_yaks__delabc', data = replace(data, '"name":"c_yaks"', '"name":"c_yaks__delabc"') WHERE name = 'c_yaks'`,
		`UPDATE m_objects_fields SET entity = 'c_yaks__delabc' WHERE entity = 'c_yaks'`,
	} {
		if _, err := db.Exec(hide); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	c.do("GET", c.base+"/data/c_yaks/records", nil, 404)

	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "yaks", "label": "Yak"}, 201)
	if got := c.do("GET", c.base+"/data/c_yaks/records", nil, 200)["total"].(float64); got != 0 {
		t.Fatalf("the hidden rows came back: %v", got)
	}
	if text := stored(t, dir, c); strings.Contains(text, "Yolanda") || strings.Contains(text, "__del") {
		t.Fatal("the hidden object is still stored")
	}
}

func TestDeletingAFieldErasesItsValues(t *testing.T) {
	c, dir := signUpIn(t)
	export := func() string {
		request := httptest.NewRequest("GET", c.base+"/export", nil)
		request.Header.Set("Authorization", "Bearer "+c.token)
		recorder := httptest.NewRecorder()
		c.handler.ServeHTTP(recorder, request)
		return recorder.Body.String()
	}
	fields := c.base + "/admin/objects/accounts/fields"
	c.do("POST", fields, map[string]any{"name": "quagga", "label": "Quagga", "type": "enum", "options": []string{"Quokka gold", "Quokka silver"}}, 201)
	c.do("POST", fields, map[string]any{"name": "quoll_id", "label": "Quoll", "type": "link", "link_entity": "contacts"}, 201)
	contact := c.do("POST", c.base+"/data/contacts/records", map[string]any{"last_name": "Quollson"}, 201)
	account := c.do("POST", c.base+"/data/accounts/records",
		map[string]any{"name": "Acme", "c_quagga": "Quokka gold", "c_quoll_id": contact["id"]}, 201)
	one := c.base + "/data/accounts/records/" + account["id"].(string)
	c.do("PATCH", one, map[string]any{"c_quagga": "Quokka silver"}, 200)
	if text := export(); !strings.Contains(text, "Quokka silver") || !strings.Contains(text, "c_quoll_id") {
		t.Fatal("the export does not hold the values before the delete")
	}

	// A rule that tests the field stops the delete, and the values stay.
	rule := c.do("POST", c.base+"/admin/objects/accounts/rules", map[string]any{"name": "Needs one",
		"actions": []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"c_quagga"}}}}, 201)
	c.do("DELETE", fields+"/c_quagga", nil, 409)
	if got := c.do("GET", one, nil, 200)["fields"].(map[string]any)["c_quagga"]; got != "Quokka silver" {
		t.Fatalf("a refused delete left %v", got)
	}
	c.do("DELETE", c.base+"/admin/objects/accounts/rules/"+rule["id"].(string), nil, 204)

	c.do("DELETE", fields+"/c_quagga", nil, 204)
	c.do("DELETE", fields+"/c_quoll_id", nil, 204)
	for where, text := range map[string]string{"the database": stored(t, dir, c), "the export": export()} {
		for _, trace := range []string{"quagga", "Quagga", "Quokka", "c_quoll", "Quoll\""} {
			if at := strings.Index(text, trace); at >= 0 {
				t.Fatalf("%q is still in %s: ...%s...", trace, where, text[max(0, at-120):min(len(text), at+120)])
			}
		}
	}
	// The row and the contact it pointed at are kept.
	got := c.do("GET", one, nil, 200)["fields"].(map[string]any)
	if got["name"] != "Acme" || got["c_quagga"] != nil || got["c_quoll_id"] != nil || got["c_quoll_name"] != nil {
		t.Fatalf("the account reads %v", got)
	}
	c.do("GET", c.base+"/data/contacts/records/"+contact["id"].(string), nil, 200)

	// The same name again starts empty, and may be another kind of field.
	c.do("POST", fields, map[string]any{"name": "quagga", "label": "Quagga", "type": "int"}, 201)
	if got := c.do("GET", one, nil, 200)["fields"].(map[string]any)["c_quagga"]; got != nil {
		t.Fatalf("the old value came back: %v", got)
	}
	if got := c.do("PATCH", one, map[string]any{"c_quagga": 7}, 200)["fields"].(map[string]any)["c_quagga"]; got != float64(7) {
		t.Fatalf("the new field holds %v", got)
	}
	c.do("DELETE", fields+"/name", nil, 403)
}

// A field removed before deleting erased kept its values. Making the name
// again must not bring them back.
func TestAFieldRemovedEarlierDoesNotComeBack(t *testing.T) {
	c, dir := signUpIn(t)
	fields := c.base + "/admin/objects/accounts/fields"
	c.do("POST", fields, map[string]any{"name": "tier", "label": "Tier", "type": "varchar"}, 201)
	account := c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Acme", "c_tier": "Xylophone"}, 201)
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM m_objects_fields WHERE entity = 'accounts' AND name = 'c_tier'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	c.do("POST", fields, map[string]any{"name": "tier", "label": "Tier", "type": "varchar"}, 201)
	if got := c.do("GET", c.base+"/data/accounts/records/"+account["id"].(string), nil, 200)["fields"].(map[string]any)["c_tier"]; got != nil {
		t.Fatalf("the old value came back: %v", got)
	}
	if strings.Contains(stored(t, dir, c), "Xylophone") {
		t.Fatal("the old value is still stored")
	}
}
