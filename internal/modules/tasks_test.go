package modules_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

// file opens the organisation's own database beside the server.
func file(t *testing.T, c client, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func run(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// restarted is the same CRM served by a program started again.
func restarted(t *testing.T, c client, dir string) client {
	t.Helper()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true}, modules.All(gsync.Config{DataDir: dir})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	c.handler = app
	return c
}

func (c client) list(path, key string) []map[string]any {
	c.t.Helper()
	var out []map[string]any
	for _, one := range c.do("GET", c.base+path, nil, 200)[key].([]any) {
		out = append(out, one.(map[string]any))
	}
	return out
}

func TestCompletingATaskStampsTheTime(t *testing.T) {
	c := signUp(t)
	tasks := c.base + "/data/tasks/records"
	task := c.do("POST", tasks, map[string]any{"name": "Call"}, 201)
	at := func(row map[string]any) any { return row["fields"].(map[string]any)["completed_at"] }
	fields := task["fields"].(map[string]any)
	if fields["type"] != "Task" || fields["status"] != "Open" || at(task) != nil {
		t.Fatalf("a new task = %v", fields)
	}
	one := tasks + "/" + task["id"].(string)
	stamp, _ := at(c.do("PATCH", one, map[string]any{"status": "Completed"}, 200)).(string)
	when, err := time.Parse(time.RFC3339, stamp)
	if err != nil || time.Since(when).Abs() > time.Minute {
		t.Fatalf("completed at %q: %v", stamp, err)
	}
	// Another edit, and sending the whole row back, keep it. Nobody sets it.
	c.do("PATCH", one, map[string]any{"name": "Called", "status": "Completed", "completed_at": stamp}, 200)
	c.do("PATCH", one, map[string]any{"completed_at": "2020-01-01T00:00:00Z"}, 400)
	c.do("POST", tasks, map[string]any{"name": "Past", "status": "Completed", "completed_at": "2020-01-01T00:00:00Z"}, 400)
	if kept := at(c.do("PATCH", one, map[string]any{"completed_at": nil}, 200)); kept != stamp {
		t.Fatalf("completed at %v, want %s", kept, stamp)
	}
	if again := at(c.do("PATCH", one, map[string]any{"status": "Open"}, 200)); again != nil {
		t.Fatalf("opened again, it still has %v", again)
	}
	if born := at(c.do("POST", tasks, map[string]any{"name": "Did it", "type": "Event", "status": "Completed"}, 201)); born == nil {
		t.Fatal("a task added as Completed has no time")
	}
	c.do("POST", tasks, map[string]any{"name": "Bad", "type": "Meeting"}, 400)
	count := func(query string) int { return int(c.do("GET", tasks+"?"+query, nil, 200)["total"].(float64)) }
	if all, events, others := count(""), count("filter=type:Event"), count("not=type:Event"); events == 0 || events+others != all ||
		count("not=completed_at:") != count("filter=status:Completed") {
		t.Fatalf("%d tasks, %d events, %d others", all, events, others)
	}
	c.do("GET", tasks+"?not=nope:1", nil, 400)

	// The CRM's own choices stay; the owner may add some.
	status, kind := c.base+"/admin/objects/tasks/fields/status", c.base+"/admin/objects/tasks/fields/type"
	c.do("PATCH", status, map[string]any{"options": []string{"Open", "Finished"}}, 400)
	c.do("PATCH", kind, map[string]any{"options": []string{"Task", "Event"}}, 400)
	c.do("PATCH", status, map[string]any{"options": []string{"Open", "Waiting", "Completed"}}, 200)
	if waiting := at(c.do("PATCH", one, map[string]any{"status": "Waiting"}, 200)); waiting != nil {
		t.Fatalf("waiting, completed at %v", waiting)
	}
}

func TestTasksOfAnEarlierVersionAreCarriedOver(t *testing.T) {
	c, dir := signUpIn(t)
	ids := map[string]string{}
	for _, name := range []string{"open", "going", "done", "parked"} {
		ids[name] = c.do("POST", c.base+"/data/tasks/records", map[string]any{"name": name}, 201)["id"].(string)
	}
	rule := func(name string, condition, action map[string]any) {
		c.do("POST", c.base+"/admin/objects/tasks/rules", map[string]any{"name": name,
			"conditions": []any{condition}, "actions": []any{action}}, 201)
	}
	when := func(operator string, value any) map[string]any {
		if list, many := value.([]string); many {
			return map[string]any{"field_name": "status", "operator": operator, "values": list}
		}
		return map[string]any{"field_name": "status", "operator": operator, "value": value}
	}
	must := map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"due_date"}}
	rule("done", when("EQUALS", "Done"), must)
	rule("going", when("EQUALS", "In Progress"), must)
	rule("not finished", when("IN", []string{"Open", "In Progress"}), must)
	rule("started", when("NOT_IN", []string{"In Progress", "Done"}), must)
	rule("part", when("CONTAINS", "progress"), must)
	rule("whole", when("CONTAINS", "done"), must)
	rule("must be", map[string]any{"field_name": "name", "operator": "EQUALS", "value": "x"},
		map[string]any{"type": "ENFORCE_VALUE", "field_name": "status", "value": "Done"})
	rule("other field", map[string]any{"field_name": "name", "operator": "EQUALS", "value": "Done"}, must)

	// The same CRM as version 10 left it, its owner having added a status.
	db := file(t, c, dir)
	run(t, db,
		`DELETE FROM m_platform_steps`,
		`DELETE FROM m_objects_fields WHERE entity = 'tasks' AND name IN ('type', 'completed_at')`,
		`UPDATE m_objects_fields SET data = json_set(data, '$.options', json('["Open","In Progress","Parked","Done"]'), '$.default_value', 'In Progress')
			WHERE entity = 'tasks' AND name = 'status'`,
		`UPDATE schemas SET schema_json = json_set(json_remove(schema_json, '$.fields.type', '$.fields.completed_at'),
			'$.fields.status.options', json('["Open","In Progress","Parked","Done"]')) WHERE entity = 'tasks'`,
		`DROP INDEX ix_tasks_type`, `ALTER TABLE r_tasks DROP COLUMN f_type`, `ALTER TABLE r_tasks DROP COLUMN f_completed_at`,
		`UPDATE r_tasks SET f_status = 'Done' WHERE f_status = 'Completed'`,
		`UPDATE r_tasks SET f_status = 'In Progress' WHERE id = '`+ids["going"]+`'`,
		`UPDATE r_tasks SET f_status = 'Done' WHERE id = '`+ids["done"]+`'`,
		`UPDATE r_tasks SET f_status = 'Parked' WHERE id = '`+ids["parked"]+`'`,
	)
	stamps := func() (text string) {
		if err := db.QueryRow(`SELECT group_concat(id || updated_at || version) || (SELECT COUNT(*) FROM events) FROM (SELECT * FROM r_tasks ORDER BY id)`).Scan(&text); err != nil {
			t.Fatal(err)
		}
		return text
	}
	before := stamps()

	// A program is served first; no screen has been opened.
	c = restarted(t, c, dir)
	rows := c.list("/data/tasks/records?page_size=100", "records")
	want := map[string]string{"open": "Open", "going": "Open", "done": "Completed", "parked": "Parked", "Sign the referral agreement": "Completed"}
	for _, row := range rows {
		fields := row["fields"].(map[string]any)
		if status := want[fields["name"].(string)]; status != "" && fields["status"] != status || fields["type"] == nil || fields["completed_at"] != nil {
			t.Errorf("carried over = %v", fields)
		}
	}
	if len(rows) != 9 || stamps() != before {
		t.Errorf("%d rows; edited: %v", len(rows), stamps() != before)
	}
	names := map[string]map[string]any{}
	for _, rule := range c.list("/admin/objects/tasks/rules", "rules") {
		name, note, _ := strings.Cut(rule["name"].(string), " (turned off")
		names[name] = rule
		if off := slices.Contains([]string{"going", "started", "part"}, name); rule["enabled"] == off || (note != "") != off {
			t.Errorf("rule %v, enabled %v", rule["name"], rule["enabled"])
		}
	}
	condition := func(name string) map[string]any { return names[name]["conditions"].([]any)[0].(map[string]any) }
	if condition("done")["value"] != "Completed" || condition("going")["value"] != "Open" || condition("whole")["value"] != "Completed" ||
		len(condition("not finished")["values"].([]any)) != 1 || condition("other field")["value"] != "Done" ||
		names["must be"]["actions"].([]any)[0].(map[string]any)["value"] != "Completed" {
		t.Errorf("rules = %v", names)
	}
	if fresh := c.do("POST", c.base+"/data/tasks/records", map[string]any{"name": "New", "due_date": "2030-01-01"}, 201)["fields"].(map[string]any); fresh["status"] != "Open" {
		t.Errorf("a new task = %v", fresh)
	}
	c.do("PATCH", c.base+"/data/tasks/records/"+ids["open"], map[string]any{"status": "Done", "due_date": "2030-01-01"}, 400)

	// Once only: a later start leaves what the owner does since then.
	run(t, db, `UPDATE r_tasks SET f_type = NULL WHERE id = '`+ids["open"]+`'`)
	c = restarted(t, c, dir)
	c.do("POST", c.base+"/setup/crm", nil, 200)
	if again := c.do("GET", c.base+"/data/tasks/records/"+ids["open"], nil, 200)["fields"].(map[string]any); again["type"] != nil {
		t.Errorf("changed again: %v", again)
	}
}

// What an owner once named like a field Tasks has since got makes room for it.
func TestAnEarlierCustomFieldMakesRoomOnTasks(t *testing.T) {
	c, dir := signUpIn(t)
	c.do("POST", c.base+"/admin/objects/tasks/fields", map[string]any{"name": "type", "label": "Kind", "type": "varchar"}, 201)
	id := c.do("POST", c.base+"/data/tasks/records", map[string]any{"name": "Old", "c_type": "Errand"}, 201)["id"].(string)
	db := file(t, c, dir)
	run(t, db, `DELETE FROM m_platform_steps`,
		`DELETE FROM m_objects_fields WHERE entity = 'tasks' AND name = 'type'`,
		`UPDATE schemas SET schema_json = json_remove(schema_json, '$.fields.type') WHERE entity = 'tasks'`,
		`DROP INDEX ix_tasks_type`, `ALTER TABLE r_tasks DROP COLUMN f_type`)
	earlier(t, c, dir, nil, map[string][]string{"tasks": {"c_type"}})
	c = restarted(t, c, dir)
	if row := c.do("GET", c.base+"/data/tasks/records/"+id, nil, 200)["fields"].(map[string]any); row["type"] != "Task" || row["c_type"] != "Errand" {
		t.Fatalf("row = %v", row)
	}
}
