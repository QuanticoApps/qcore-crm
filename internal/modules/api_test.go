package modules_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules"
	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/tenant"
)

type client struct {
	t       *testing.T
	handler http.Handler
	token   string
	base    string
}

// do sends a request, fails unless the status is want, and decodes the body.
func (c client) do(method, path string, body any, want int) map[string]any {
	c.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	if body == nil {
		encoded = nil
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	recorder := httptest.NewRecorder()
	c.handler.ServeHTTP(recorder, request)
	if recorder.Code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, recorder.Code, want, recorder.Body.String())
	}
	out := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &out)
	return out
}

// signUp starts a server and returns a client signed in to a new organisation.
func signUp(t *testing.T) client {
	t.Helper()
	c, _ := signUpIn(t)
	return c
}

// signUpIn also returns the data directory.
func signUpIn(t *testing.T) (client, string) {
	t.Helper()
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir, OpenSignup: true},
		modules.All(gsync.Config{DataDir: dir})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	c := client{t: t, handler: app}
	session := c.do("POST", "/v1/auth/register",
		map[string]any{"email": "owner@example.com", "password": "a long enough passphrase", "org_name": "Acme"}, 201)
	c.token = session["access_token"].(string)
	c.base = "/v1/t/" + session["tenant_id"].(string)
	c.do("POST", c.base+"/setup/crm", nil, 200)
	return c, dir
}

func TestFieldsAndRules(t *testing.T) {
	c := signUp(t)
	fields := c.base + "/admin/objects/accounts/fields"
	rules := c.base + "/admin/objects/accounts/rules"
	accounts := c.base + "/data/accounts/records"

	c.do("POST", fields, map[string]any{"name": "c_seats", "label": "Seats", "type": "float", "min_value": 0}, 201)
	c.do("POST", fields, map[string]any{"name": "c_tier", "label": "Tier", "type": "enum", "options": []string{"Free", "Paid"}}, 201)
	c.do("POST", accounts, map[string]any{"name": "Low", "c_seats": -1}, 400)
	c.do("PATCH", fields+"/c_seats", map[string]any{"min_value": nil}, 200)
	c.do("POST", accounts, map[string]any{"name": "Low", "c_seats": -1}, 201)

	rule := c.do("POST", rules, map[string]any{"name": "Paid needs seats",
		"conditions": []any{map[string]any{"field_name": "c_tier", "operator": "EQUALS", "value": "Paid"}},
		"actions":    []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"c_seats"}, "error_message": "Say how many seats"}},
	}, 201)
	id := rule["id"].(string)

	refused := c.do("POST", accounts, map[string]any{"name": "Acme", "c_tier": "Paid"}, 422)
	if !strings.Contains(refused["error"].(string), "c_seats: Say how many seats") {
		t.Fatalf("refusal = %v", refused["error"])
	}
	made := c.do("POST", accounts, map[string]any{"name": "Acme", "c_tier": "Paid", "c_seats": 5}, 201)
	one := accounts + "/" + made["id"].(string)
	c.do("PATCH", one, map[string]any{"c_seats": nil}, 422)

	// A field a rule uses stays until the rule goes.
	c.do("DELETE", fields+"/c_seats", nil, 409)
	c.do("PATCH", rules+"/"+id, map[string]any{"enabled": false}, 200)
	c.do("PATCH", one, map[string]any{"c_seats": nil}, 200)
	c.do("DELETE", rules+"/"+id, nil, 204)
	c.do("DELETE", fields+"/c_seats", nil, 204)
	c.do("DELETE", fields+"/name", nil, 403)

	c.do("POST", rules, map[string]any{"name": "Bad", "actions": []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"nope"}}}}, 400)
	c.do("POST", rules, map[string]any{"name": "Bad", "conditions": []any{map[string]any{"field_name": "name", "operator": "GREATER_THAN", "value": 1}},
		"actions": []any{map[string]any{"type": "BLOCK_SAVE"}}}, 400)
}

func TestCustomObject(t *testing.T) {
	c := signUp(t)
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "projects", "label": "Project"}, 201)
	c.do("POST", c.base+"/admin/objects/c_projects/fields",
		map[string]any{"name": "account_id", "label": "Account", "type": "link", "link_entity": "accounts"}, 201)
	c.do("POST", c.base+"/admin/objects/c_projects/rules",
		map[string]any{"name": "No changes", "trigger_on_create": false, "actions": []any{map[string]any{"type": "BLOCK_SAVE", "error_message": "Closed"}}}, 201)
	account := c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Acme"}, 201)
	project := c.do("POST", c.base+"/data/c_projects/records",
		map[string]any{"name": "Rollout", "c_account_id": account["id"]}, 201)
	one := c.base + "/data/c_projects/records/" + project["id"].(string)
	got := c.do("GET", one, nil, 200)
	if got["fields"].(map[string]any)["c_account_name"] != "Acme" {
		t.Fatalf("link name = %v", got["fields"])
	}
	c.do("PATCH", one, map[string]any{"name": "Other"}, 422)
	c.do("GET", one+"/emails", nil, 200)

	// Deleting the object takes its rules with it.
	c.do("DELETE", c.base+"/admin/objects/c_projects", nil, 204)
	c.do("GET", c.base+"/data/c_projects/records", nil, 404)
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "projects", "label": "Project"}, 201)
	left := c.do("GET", c.base+"/admin/objects/c_projects/rules", nil, 200)
	if n := len(left["rules"].([]any)); n != 0 {
		t.Fatalf("rules left behind: %d", n)
	}
}

func TestNothingElseIsServed(t *testing.T) {
	c := signUp(t)
	for _, path := range []string{
		"/mcp", "/v1/tenants", "/v1/platform/users", "/v1/auth/invite",
		c.base + "/data/communications/records", c.base + "/sql", c.base + "/events", c.base + "/subscriptions",
		c.base + "/snapshot", c.base + "/keys", c.base + "/data/accounts/records/x/history", c.base + "/bulk/accounts",
		c.base + "/records/accounts/x", c.base + "/users", c.base + "/org/settings",
	} {
		c.do("GET", path, nil, 404)
	}
	anonymous := client{t: t, handler: c.handler}
	anonymous.do("GET", c.base+"/data/accounts/records", nil, 401)
	other := anonymous.do("POST", "/v1/auth/register",
		map[string]any{"email": "other@example.com", "password": "another long passphrase", "org_name": "Other"}, 201)
	stranger := client{t: t, handler: c.handler, token: other["access_token"].(string)}
	stranger.do("GET", c.base+"/data/accounts/records", nil, 401)
}

func TestSessions(t *testing.T) {
	c := signUp(t)
	login := c.do("POST", "/v1/auth/login", map[string]any{"email": "owner@example.com", "password": "a long enough passphrase"}, 200)
	refresh := map[string]any{"refresh_token": login["refresh_token"]}
	renewed := c.do("POST", "/v1/auth/refresh", refresh, 200)
	// A second use of a refresh token ends the whole family.
	c.do("POST", "/v1/auth/refresh", refresh, 401)
	after := client{t: t, handler: c.handler, token: renewed["access_token"].(string)}
	after.do("GET", "/v1/auth/me", nil, 401)
	c.do("GET", "/v1/auth/me", nil, 200)
	c.do("POST", "/v1/auth/logout", nil, 200)
	c.do("GET", "/v1/auth/me", nil, 401)
	c.do("POST", "/v1/auth/login", map[string]any{"email": "owner@example.com", "password": "wrong password here"}, 401)
}

func TestPasswordChangeAndReset(t *testing.T) {
	c, dir := signUpIn(t)
	login := func(password string, want int) map[string]any {
		t.Helper()
		return c.do("POST", "/v1/auth/login", map[string]any{"email": "owner@example.com", "password": password}, want)
	}
	c.do("POST", "/v1/auth/password", map[string]any{"current_password": "wrong one here", "new_password": "another long passphrase"}, 400)
	changed := c.do("POST", "/v1/auth/password", map[string]any{
		"current_password": "a long enough passphrase", "new_password": "another long passphrase"}, 200)
	c.do("GET", "/v1/auth/me", nil, 401) // the old sign-in has ended
	c.token = changed["access_token"].(string)
	c.do("GET", "/v1/auth/me", nil, 200)

	temporary, _, err := signin.Reset(context.Background(), dir, "Owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	c.do("GET", "/v1/auth/me", nil, 401)
	login("another long passphrase", 401)
	login(temporary, 200)
	if _, _, err := signin.Reset(context.Background(), dir, "nobody@example.com"); err == nil {
		t.Fatal("reset an account that does not exist")
	}
}

func TestKeys(t *testing.T) {
	c := signUp(t)
	made := c.do("POST", "/v1/auth/keys", map[string]any{"name": "script"}, 201)
	program := c
	program.token = made["key"].(string)
	accounts := c.base + "/data/accounts/records"
	program.do("POST", accounts, map[string]any{"name": "From a script"}, 201)
	program.do("GET", "/v1/auth/me", nil, 200)
	program.do("GET", "/v1/auth/keys", nil, 403)
	program.do("POST", "/v1/auth/keys", map[string]any{"name": "more"}, 403)
	program.do("POST", "/v1/auth/password", map[string]any{"current_password": "x", "new_password": "y"}, 403)
	program.do("GET", "/v1/t/someone-else/data/accounts/records", nil, 404)
	c.do("DELETE", "/v1/auth/keys/"+made["id"].(string), nil, 200)
	program.do("GET", accounts, nil, 401)
}

func TestAssistantTools(t *testing.T) {
	c := signUp(t)
	program := c
	program.token = c.do("POST", "/v1/auth/keys", map[string]any{"name": "assistant"}, 201)["key"].(string)
	use := func(tool string, arguments map[string]any) (bool, string) {
		t.Helper()
		out := program.do("POST", c.base+"/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": arguments}}, 200)
		result := out["result"].(map[string]any)
		return result["isError"].(bool), result["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	if failed, text := use("create_row", map[string]any{"tab": "accounts", "values": map[string]any{"name": "Engines"}}); failed {
		t.Fatal(text)
	}
	if failed, text := use("search_rows", map[string]any{"tab": "accounts", "search": "eng"}); failed || !strings.Contains(text, "Engines") {
		t.Fatal(text)
	}
	if failed, _ := use("list_fields", map[string]any{"tab": "../../keys"}); !failed {
		t.Fatal("stepped outside the route")
	}
	program.do("POST", c.base+"/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, 202)
	c.token = ""
	c.do("POST", c.base+"/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, 401)
}

func TestOnlyTheFirstAccountAndGuessingIsSlowed(t *testing.T) {
	dir := t.TempDir()
	manager, err := tenant.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	app, err := platform.New(manager, platform.Config{DataDir: dir}, modules.All(gsync.Config{DataDir: dir})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(); _ = manager.Close() })
	c := client{t: t, handler: app}
	account := func(email, password string) map[string]any {
		return map[string]any{"email": email, "password": password, "org_name": "Acme"}
	}
	c.do("POST", "/v1/auth/register", account("owner@example.com", "a long enough passphrase"), 201)
	c.do("POST", "/v1/auth/register", account("second@example.com", "a long enough passphrase"), 403)

	// Ten wrong guesses lock that visitor out, not the owner elsewhere.
	signIn := func(password, from string, want int) {
		t.Helper()
		body := `{"email":"owner@example.com","password":"` + password + `"}`
		request := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(body))
		request.RemoteAddr = from + ":1000"
		recorder := httptest.NewRecorder()
		app.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("sign in from %s: %d, want %d: %s", from, recorder.Code, want, recorder.Body.String())
		}
	}
	for range 10 {
		signIn("wrong", "10.0.0.1", 401)
	}
	signIn("a long enough passphrase", "10.0.0.1", 429)
	signIn("a long enough passphrase", "10.0.0.2", 200)

	key, organisation, err := signin.Keygen(context.Background(), dir, "owner@example.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	c.base = "/v1/t/" + organisation
	c.token = key
	c.do("GET", c.base+"/metadata/objects", nil, 200)
	c.token = "qk_wrong"
	for range 30 {
		c.do("GET", c.base+"/metadata/objects", nil, 401)
	}
	c.do("GET", c.base+"/metadata/objects", nil, 429)
}

func TestTasksAreBuiltIn(t *testing.T) {
	c := signUp(t)
	account := c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Acme"}, 201)
	contact := c.do("POST", c.base+"/data/contacts/records", map[string]any{"last_name": "Lovelace", "account_id": account["id"]}, 201)
	tasks := c.base + "/data/tasks/records"
	task := c.do("POST", tasks, map[string]any{"name": "Call back", "due_date": "2030-01-31",
		"account_id": account["id"], "contact_id": contact["id"]}, 201)
	fields := task["fields"].(map[string]any)
	if fields["status"] != "Open" || fields["account_name"] != "Acme" || fields["contact_name"] != "Lovelace" {
		t.Fatalf("task = %v", fields)
	}
	c.do("POST", tasks, map[string]any{"due_date": "2030-01-31"}, 400)
	c.do("POST", tasks, map[string]any{"name": "Bad", "status": "Someday"}, 400)
	c.do("PATCH", tasks+"/"+task["id"].(string), map[string]any{"status": "Completed"}, 200)
	c.do("DELETE", c.base+"/admin/objects/tasks", nil, 403)

	// Deleting the account leaves the task, without its link.
	c.do("DELETE", c.base+"/data/accounts/records/"+account["id"].(string), nil, 204)
	left := c.do("GET", tasks+"/"+task["id"].(string), nil, 200)["fields"].(map[string]any)
	if left["account_id"] != nil || left["contact_name"] != "Lovelace" {
		t.Fatalf("after the account went: %v", left)
	}
}

func TestAnEmptyCRMStartsWithSampleRowsOnce(t *testing.T) {
	c := signUp(t)
	rows := func(tab string) []map[string]any {
		var out []map[string]any
		for _, row := range c.do("GET", c.base+"/data/"+tab+"/records?page_size=100", nil, 200)["records"].([]any) {
			fields := row.(map[string]any)["fields"].(map[string]any)
			fields["id"] = row.(map[string]any)["id"]
			out = append(out, fields)
		}
		return out
	}
	accounts, contacts, tasks := rows("accounts"), rows("contacts"), rows("tasks")
	types := map[string]int{}
	for _, account := range accounts {
		types[account["type"].(string)]++
	}
	if len(accounts) != 9 || types["Customer"] != 3 || types["Prospect"] != 3 || types["Partner"] != 3 {
		t.Fatalf("accounts by type = %v", types)
	}
	if len(contacts) != 6 || len(tasks) != 5 {
		t.Fatalf("contacts = %d, tasks = %d", len(contacts), len(tasks))
	}
	for _, row := range append(accounts, contacts...) {
		if !strings.HasSuffix(row["email"].(string), ".example") {
			t.Fatalf("an address real mail could match: %v", row["email"])
		}
	}
	for _, row := range append(contacts, tasks...) {
		if name, _ := row["account_name"].(string); name == "" {
			t.Fatalf("no account on %v", row)
		}
	}

	// Deleted sample rows stay deleted when the screens set up again.
	for _, tab := range []string{"tasks", "contacts", "accounts"} {
		for _, row := range rows(tab) {
			c.do("DELETE", c.base+"/data/"+tab+"/records/"+row["id"].(string), nil, 204)
		}
	}
	c.do("POST", c.base+"/setup/crm", nil, 200)
	if left := len(rows("accounts")) + len(rows("contacts")) + len(rows("tasks")); left != 0 {
		t.Fatalf("sample rows came back: %d", left)
	}
}

func TestListsFilterByField(t *testing.T) {
	c := signUp(t)
	c.do("POST", c.base+"/admin/objects/accounts/fields", map[string]any{"name": "c_seats", "label": "Seats", "type": "float"}, 201)
	c.do("POST", c.base+"/admin/objects/accounts/fields", map[string]any{"name": "c_vip", "label": "VIP", "type": "bool"}, 201)
	big := c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Big 100%", "industry": "Legal", "c_seats": 40, "c_vip": true}, 201)
	total := func(tab, query string) int {
		return int(c.do("GET", c.base+"/data/"+tab+"/records?"+query, nil, 200)["total"].(float64))
	}
	atlas := c.do("GET", c.base+"/data/accounts/records?search=Atlas", nil, 200)["records"].([]any)[0].(map[string]any)["id"].(string)
	for query, want := range map[string]int{
		"filter=domain:LEGAL":                       1, // text: contains, any case
		"filter=industry:Legal":                     2, // a choice must equal
		"filter=industry:legal":                     0,
		"filter=industry:Legal&filter=type:Partner": 1, // all must hold
		"filter=type:":                              1, // empty: rows without one
		"filter=name:100%25":                        1, // % is not a wildcard
		"filter=c_seats:40":                         1,
		"filter=c_vip:true":                         1,
		"filter=c_vip:false":                        9,
		"filter=id:" + big["id"].(string):           1,
		"filter=id:acc":                             0, // the id must equal
	} {
		if got := total("accounts", query); got != want {
			t.Errorf("accounts?%s = %d, want %d", query, got, want)
		}
	}
	if got := total("contacts", "filter=account_id:"+atlas); got != 1 {
		t.Errorf("contacts of Atlas Accounting = %d", got)
	}
	if got := total("tasks", "filter=status:Open"); got != 4 {
		t.Errorf("open tasks = %d", got)
	}
	c.do("GET", c.base+"/data/accounts/records?filter=nope:1", nil, 400)
	c.do("GET", c.base+"/data/accounts/records?filter=c_seats:many", nil, 400)
	c.do("GET", c.base+"/data/accounts/records?filter=industry", nil, 400)
}

func TestBuiltInChoicesAndOlderCRMs(t *testing.T) {
	c, dir := signUpIn(t)
	accounts := c.base + "/data/accounts/records"
	options := func(tab, name string) (string, []string) {
		request := httptest.NewRequest("GET", c.base+"/metadata/objects/"+tab+"/fields", nil)
		request.Header.Set("Authorization", "Bearer "+c.token)
		recorder := httptest.NewRecorder()
		c.handler.ServeHTTP(recorder, request)
		var fields []struct {
			Name, Type, Label string
			Options           []string
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &fields); err != nil {
			t.Fatal(err)
		}
		for _, f := range fields {
			if f.Name == name {
				return f.Type + " " + f.Label, f.Options
			}
		}
		t.Fatalf("no field %s on %s", name, tab)
		return "", nil
	}
	for _, field := range [][2]string{{"accounts", "type"}, {"accounts", "industry"}, {"contacts", "salutation_name"}} {
		if kind, choices := options(field[0], field[1]); !strings.HasPrefix(kind, "enum ") || len(choices) < 5 {
			t.Fatalf("%s.%s = %s %v", field[0], field[1], kind, choices)
		}
	}
	// Nothing is chosen for a new row, and a value outside the choices is refused.
	plain := c.do("POST", accounts, map[string]any{"name": "Plain"}, 201)["fields"].(map[string]any)
	if plain["type"] != nil || plain["industry"] != nil {
		t.Fatalf("a new account starts with %v, %v", plain["type"], plain["industry"])
	}
	c.do("POST", accounts, map[string]any{"name": "Odd", "type": "Reseller"}, 400)
	c.do("POST", accounts, map[string]any{"name": "Fine", "type": "Vendor", "industry": "Technology"}, 201)

	// An older CRM: the two fields are text, renamed by its owner, and hold values of their own.
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`UPDATE m_objects_fields SET data = json_remove(json_set(data, '$.type', 'varchar', '$.label', 'Kind'), '$.options')
			WHERE entity = 'accounts' AND name IN ('type', 'industry')`,
		`UPDATE schemas SET schema_json = json_set(schema_json, '$.fields.type', json('{"type":"varchar"}'),
			'$.fields.industry', json('{"type":"varchar"}')) WHERE entity = 'accounts'`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if kind, _ := options("accounts", "type"); kind != "varchar Kind" {
		t.Fatalf("the older CRM was not set up: %s", kind)
	}
	old := c.do("POST", accounts, map[string]any{"name": "Old", "type": "Reseller", "industry": "Aerospace"}, 201)
	c.do("POST", c.base+"/setup/crm", nil, 200)
	c.do("POST", c.base+"/setup/crm", nil, 200)
	kind, choices := options("accounts", "type")
	if kind != "enum Kind" || !slices.Contains(choices, "Reseller") || !slices.Contains(choices, "Vendor") ||
		len(choices) != 6 {
		t.Fatalf("after the update type = %s %v", kind, choices)
	}
	if _, choices := options("accounts", "industry"); !slices.Contains(choices, "Aerospace") {
		t.Fatalf("after the update industry = %v", choices)
	}
	// The old row keeps its values, can be saved, and its value can be chosen again.
	id := old["id"].(string)
	kept := c.do("PATCH", accounts+"/"+id, map[string]any{"name": "Old and renamed"}, 200)["fields"].(map[string]any)
	if kept["type"] != "Reseller" || kept["industry"] != "Aerospace" {
		t.Fatalf("the old row lost a value: %v", kept)
	}
	c.do("PATCH", accounts+"/"+id, map[string]any{"type": "Customer"}, 200)
	c.do("PATCH", accounts+"/"+id, map[string]any{"type": "Reseller"}, 200)
	c.do("PATCH", accounts+"/"+id, map[string]any{"type": "Nonsense"}, 400)
	if got := int(c.do("GET", accounts+"?filter=type:Reseller", nil, 200)["total"].(float64)); got != 1 {
		t.Fatalf("filter on the kept value found %d", got)
	}
}

func TestCustomNamesStartWithC(t *testing.T) {
	c := signUp(t)
	fields := c.base + "/admin/objects/accounts/fields"
	for typed, want := range map[string]string{"rating": "c_rating", "cScore": "c_score", "c_rank": "c_rank",
		"TotalAmount": "c_total_amount", "city_code": "c_city_code"} {
		if got := c.do("POST", fields, map[string]any{"name": typed, "label": "A field", "type": "varchar"}, 201)["name"]; got != want {
			t.Errorf("field typed as %q is named %v, want %s", typed, got, want)
		}
	}
	c.do("POST", fields, map[string]any{"name": "rating", "label": "Again", "type": "varchar"}, 409)
	c.do("POST", fields, map[string]any{"name": "c_rating", "label": "Again", "type": "varchar"}, 409)
	c.do("POST", fields, map[string]any{"name": strings.Repeat("a", 62), "label": "Long", "type": "varchar"}, 400)
	link := c.do("POST", fields, map[string]any{"name": "reseller_id", "label": "Reseller", "type": "link", "link_entity": "accounts"}, 201)
	if link["name"] != "c_reseller_id" {
		t.Fatalf("link field = %v", link["name"])
	}
	// The marked name is the one rows are written and read with; built-in names are as they were.
	parent := c.do("POST", c.base+"/data/accounts/records", map[string]any{"name": "Parent"}, 201)
	row := c.do("POST", c.base+"/data/accounts/records",
		map[string]any{"name": "Marked", "type": "Customer", "c_rating": "A", "c_reseller_id": parent["id"]}, 201)["fields"].(map[string]any)
	if row["c_rating"] != "A" || row["c_reseller_name"] != "Parent" || row["type"] != "Customer" {
		t.Fatalf("row = %v", row)
	}
	for typed, want := range map[string]string{"Invoice": "c_invoices", "cOrder": "c_orders", "c_visits": "c_visits", "shipments": "c_shipments"} {
		if got := c.do("POST", c.base+"/admin/objects", map[string]any{"name": typed, "label": "A tab"}, 201)["name"]; got != want {
			t.Errorf("tab typed as %q is named %v, want %s", typed, got, want)
		}
	}
	c.do("POST", c.base+"/admin/objects", map[string]any{"name": "invoices", "label": "Again"}, 409)
	c.do("POST", c.base+"/data/c_invoices/records", map[string]any{"name": "First"}, 201)
	c.do("GET", c.base+"/data/invoices/records", nil, 404)
}

// earlier turns marked custom names back into the form they had before names
// were marked, the way an older CRM holds them: tables, columns, schemas,
// indexes, relations, history, definitions and rules.
func earlier(t *testing.T, c client, dir string, tabs []string, fields map[string][]string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	for tab, names := range fields {
		for _, name := range names {
			old := strings.TrimPrefix(name, "c_")
			columns := map[string]string{name: old}
			if strings.HasSuffix(name, "_id") {
				columns[strings.TrimSuffix(name, "_id")+"_name"] = strings.TrimSuffix(old, "_id") + "_name"
			}
			for from, to := range columns {
				run(`ALTER TABLE "r_` + tab + `" RENAME COLUMN "f_` + from + `" TO "f_` + to + `"`)
				// A link's name is also kept in the overflow.
				run(`UPDATE "r_`+tab+`" SET _extra = replace(_extra, '"'||?1||'":', '"'||?2||'":')`, from, to)
			}
			run(`UPDATE schemas SET schema_json = json_remove(json_set(schema_json, '$.fields.'||?3, json_extract(schema_json, '$.fields.'||?2)), '$.fields.'||?2) WHERE entity = ?1`, tab, name, old)
			run(`UPDATE m_objects_fields SET name = ?3, data = json_set(data, '$.name', ?3) WHERE entity = ?1 AND name = ?2`, tab, name, old)
			run(`UPDATE field_indexes SET field = ?3 WHERE entity = ?1 AND field = ?2`, tab, name, old)
			run(`UPDATE relations SET field = ?3 WHERE entity = ?1 AND field = ?2`, tab, name, old)
			run(`DROP INDEX IF EXISTS "ix_` + tab + `_` + name + `"`)
			run(`UPDATE m_rules SET doc = replace(doc, '"'||?2||'"', '"'||?3||'"') WHERE entity = ?1`, tab, name, old)
		}
	}
	for _, tab := range tabs {
		old := strings.TrimPrefix(tab, "c_")
		run(`ALTER TABLE "r_` + tab + `" RENAME TO "r_` + old + `"`)
		for _, statement := range []string{
			`UPDATE schemas SET entity = ?2, schema_json = json_set(schema_json, '$.entity', ?2) WHERE entity = ?1`,
			`UPDATE schemas SET schema_json = replace(schema_json, '"link_entity":"'||?1||'"', '"link_entity":"'||?2||'"')`,
			`UPDATE m_objects_entities SET name = ?2, data = json_set(data, '$.name', ?2) WHERE name = ?1`,
			`UPDATE m_objects_fields SET entity = ?2, data = json_set(data, '$.entity', ?2) WHERE entity = ?1`,
			`UPDATE m_objects_fields SET data = json_set(data, '$.link_entity', ?2) WHERE json_extract(data, '$.link_entity') = ?1`,
			`UPDATE field_indexes SET entity = ?2 WHERE entity = ?1`,
			`UPDATE relations SET entity = ?2 WHERE entity = ?1`,
			`UPDATE relations SET target_entity = ?2 WHERE target_entity = ?1`,
			`UPDATE events SET entity = ?2 WHERE entity = ?1`,
			`UPDATE timeline_refs SET entity = ?2 WHERE entity = ?1`,
			`UPDATE m_rules SET entity = ?2, doc = json_set(doc, '$.entity', ?2) WHERE entity = ?1`,
		} {
			run(statement, tab, old)
		}
		// What removing a tab once left behind: a hidden copy of its definitions.
		run(`INSERT INTO m_objects_entities (name, data) VALUES (?1, json_object('name', ?1, 'is_custom', json('true')))`, old+"__delabc")
		run(`INSERT INTO m_objects_fields (entity, name, data) VALUES (?1, 'gone', json_object('entity', ?1, 'name', 'gone', 'is_custom', json('true')))`, old+"__delabc")
	}
}

// hidden counts the definitions an older removal left hidden under a tab's name.
func hidden(t *testing.T, c client, dir, tab string) int {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, strings.TrimPrefix(c.base, "/v1/t/")+".db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM m_objects_entities WHERE name = ?1 AND json_extract(data, '$.name') = ?1) +
		(SELECT COUNT(*) FROM m_objects_fields WHERE entity = ?1 AND json_extract(data, '$.entity') = ?1)`, tab+"__delabc").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestEarlierCustomNamesAreMarkedAtSetUp(t *testing.T) {
	c, dir := signUpIn(t)
	post := func(path string, body map[string]any) map[string]any {
		t.Helper()
		return c.do("POST", c.base+path, body, 201)
	}
	fields := func(tab string) map[string]string {
		t.Helper()
		request := httptest.NewRequest("GET", c.base+"/metadata/objects/"+tab+"/fields", nil)
		request.Header.Set("Authorization", "Bearer "+c.token)
		recorder := httptest.NewRecorder()
		c.handler.ServeHTTP(recorder, request)
		var list []struct {
			Name, Type string
			LinkEntity string `json:"link_entity"`
			Options    []string
			IsCustom   bool `json:"is_custom"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
			t.Fatalf("%s: %s", err, recorder.Body.String())
		}
		out := map[string]string{}
		for _, f := range list {
			if f.IsCustom {
				out[f.Name] = strings.TrimSpace(f.Type + " " + f.LinkEntity + " " + strings.Join(f.Options, "|"))
			}
		}
		return out
	}
	row := func(tab, id string) map[string]any {
		t.Helper()
		return c.do("GET", c.base+"/data/"+tab+"/records/"+id, nil, 200)["fields"].(map[string]any)
	}

	// A CRM with a custom object (a link, a choice field, a number, a rule and
	// rows), a second object linking to it, and custom fields on built-in ones.
	post("/admin/objects", map[string]any{"name": "opportunities", "label": "Opportunity"})
	for _, f := range []map[string]any{
		{"name": "account_id", "label": "Account", "type": "link", "link_entity": "accounts"},
		{"name": "stage", "label": "Stage", "type": "enum", "options": []string{"New", "Won", "Lost"}},
		{"name": "total_amount", "label": "Total", "type": "currency"},
	} {
		post("/admin/objects/c_opportunities/fields", f)
	}
	post("/admin/objects", map[string]any{"name": "visits", "label": "Visit"})
	post("/admin/objects/c_visits/fields", map[string]any{"name": "opportunity_id", "label": "Opportunity", "type": "link", "link_entity": "c_opportunities"})
	post("/admin/objects/contacts/fields", map[string]any{"name": "industry", "label": "Industry", "type": "enum", "options": []string{"Legal", "Retail"}})
	post("/admin/objects/accounts/fields", map[string]any{"name": "tier", "label": "Tier", "type": "varchar"})
	post("/admin/objects/accounts/fields", map[string]any{"name": "region", "label": "Region", "type": "varchar"})
	rule := post("/admin/objects/c_opportunities/rules", map[string]any{"name": "Won needs a total",
		"conditions": []any{map[string]any{"field_name": "c_stage", "operator": "EQUALS", "value": "Won"}},
		"actions":    []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"c_total_amount"}, "error_message": "Say how much"}}})
	account := post("/data/accounts/records", map[string]any{"name": "Acme", "c_tier": "Gold", "c_region": "North"})
	contact := post("/data/contacts/records", map[string]any{"last_name": "Lovelace", "c_industry": "Legal"})
	var deals []string
	for i, stage := range []string{"New", "Won", "Lost"} {
		deal := post("/data/c_opportunities/records", map[string]any{"name": "Deal " + stage, "c_stage": stage,
			"c_total_amount": float64(1000 * (i + 1)), "c_account_id": account["id"]})
		deals = append(deals, deal["id"].(string))
	}
	visit := post("/data/c_visits/records", map[string]any{"name": "On site", "c_opportunity_id": deals[1]})

	// Put it back the way an older CRM holds it; the two names that stay
	// marked stand for ones made since.
	earlier(t, c, dir, []string{"c_opportunities", "c_visits"}, map[string][]string{
		"c_opportunities": {"c_account_id", "c_stage", "c_total_amount"}, "c_visits": {"c_opportunity_id"},
		"contacts": {"c_industry"}, "accounts": {"c_tier"},
	})
	// tier and c_tier both exist on accounts: a collision.
	post("/admin/objects/accounts/fields", map[string]any{"name": "c_tier", "label": "Tier again", "type": "varchar"})
	if got := row("opportunities", deals[1]); got["stage"] != "Won" || got["account_name"] != "Acme" || got["total_amount"] != float64(2000) {
		t.Fatalf("the older CRM was not set up: %v", got)
	}
	if got := fields("opportunities"); got["stage"] != "enum  New|Won|Lost" || got["account_id"] != "link accounts" {
		t.Fatalf("the older CRM was not set up: %v", got)
	}

	// Set-up, twice.
	for range 2 {
		c.do("POST", c.base+"/setup/crm", nil, 200)
		if got := fields("c_opportunities"); len(got) != 4 || got["c_account_name"] != "text" || got["c_stage"] != "enum  New|Won|Lost" ||
			got["c_account_id"] != "link accounts" || got["c_total_amount"] != "currency" {
			t.Fatalf("opportunity fields = %v", got)
		}
		if got := fields("c_visits"); got["c_opportunity_id"] != "link c_opportunities" {
			t.Fatalf("visit fields = %v", got)
		}
		if got := fields("contacts"); got["c_industry"] != "enum  Legal|Retail" || len(got) != 1 {
			t.Fatalf("contact fields = %v", got)
		}
		// Every row and value is there under the new names.
		for i, stage := range []string{"New", "Won", "Lost"} {
			got := row("c_opportunities", deals[i])
			if got["name"] != "Deal "+stage || got["c_stage"] != stage || got["c_total_amount"] != float64(1000*(i+1)) ||
				got["c_account_id"] != account["id"] || got["c_account_name"] != "Acme" {
				t.Fatalf("deal %d = %v", i, got)
			}
			for _, old := range []string{"stage", "total_amount", "account_id", "account_name"} {
				if _, still := got[old]; still {
					t.Fatalf("deal %d still has %s: %v", i, old, got)
				}
			}
		}
		if got := row("c_visits", visit["id"].(string)); got["c_opportunity_id"] != deals[1] || got["c_opportunity_name"] != "Deal Won" {
			t.Fatalf("visit = %v", got)
		}
		if got := row("contacts", contact["id"].(string)); got["c_industry"] != "Legal" || got["last_name"] != "Lovelace" {
			t.Fatalf("contact = %v", got)
		}
		// The collision: both names are kept, each with its own value.
		if got := fields("accounts"); got["tier"] != "varchar" || got["c_tier"] != "varchar" || got["c_region"] != "varchar" {
			t.Fatalf("account fields = %v", got)
		}
		if got := row("accounts", account["id"].(string)); got["tier"] != "Gold" || got["c_region"] != "North" || got["type"] != nil {
			t.Fatalf("account = %v", got)
		}
	}
	c.do("PATCH", c.base+"/data/accounts/records/"+account["id"].(string), map[string]any{"tier": "Silver", "c_tier": "Other"}, 200)
	if got := row("accounts", account["id"].(string)); got["tier"] != "Silver" || got["c_tier"] != "Other" {
		t.Fatalf("the two tiers = %v", got)
	}

	// What an older removal left hidden moved with its tab.
	if hidden(t, c, dir, "opportunities") != 0 || hidden(t, c, dir, "c_opportunities") != 2 {
		t.Fatalf("hidden leftovers: %d under the old name, %d under the new", hidden(t, c, dir, "opportunities"), hidden(t, c, dir, "c_opportunities"))
	}

	// The rule, the filters, the link and the choices work under the new names.
	request := httptest.NewRequest("GET", c.base+"/admin/objects/c_opportunities/rules", nil)
	request.Header.Set("Authorization", "Bearer "+c.token)
	recorder := httptest.NewRecorder()
	c.handler.ServeHTTP(recorder, request)
	if encoded := recorder.Body.String(); !strings.Contains(encoded, rule["id"].(string)) || !strings.Contains(encoded, `"field_name":"c_stage"`) ||
		!strings.Contains(encoded, `"fields":["c_total_amount"]`) || !strings.Contains(encoded, `"entity":"c_opportunities"`) {
		t.Fatalf("rule = %s", encoded)
	}
	refused := c.do("POST", c.base+"/data/c_opportunities/records", map[string]any{"name": "No total", "c_stage": "Won"}, 422)
	if !strings.Contains(refused["error"].(string), "Say how much") {
		t.Fatalf("refusal = %v", refused)
	}
	c.do("POST", c.base+"/data/c_opportunities/records", map[string]any{"name": "Bad", "c_stage": "Maybe"}, 400)
	c.do("PATCH", c.base+"/data/c_opportunities/records/"+deals[0], map[string]any{"c_stage": "Lost"}, 200)
	total := func(tab, query string) int {
		t.Helper()
		return int(c.do("GET", c.base+"/data/"+tab+"/records?"+query, nil, 200)["total"].(float64))
	}
	if total("c_opportunities", "") != 3 || total("c_opportunities", "filter=c_stage:Lost") != 2 ||
		total("c_opportunities", "filter=c_account_id:"+account["id"].(string)) != 3 ||
		total("c_visits", "filter=c_opportunity_id:"+deals[1]) != 1 || total("contacts", "filter=c_industry:Legal") != 1 {
		t.Fatal("a list or a filter lost rows after the rename")
	}
	// A linked row still cannot be pulled out from under its link, and a new link is still checked.
	c.do("POST", c.base+"/data/c_visits/records", map[string]any{"name": "Nowhere", "c_opportunity_id": "nope"}, 400)

	// The old names are gone: an old address is refused, never written nowhere.
	c.do("GET", c.base+"/data/opportunities/records", nil, 404)
	c.do("POST", c.base+"/data/opportunities/records", map[string]any{"name": "Lost in the post"}, 404)
	c.do("GET", c.base+"/data/c_opportunities/records?filter=stage:Won", nil, 400)
	// A new field made under an old plain name is its marked form, which now exists.
	c.do("POST", c.base+"/admin/objects/c_opportunities/fields", map[string]any{"name": "stage", "label": "Stage", "type": "varchar"}, 409)
}

func TestWebAddressGetsHTTPSWhenTypedWithoutIt(t *testing.T) {
	c := signUp(t)
	records := c.base + "/data/accounts/records"
	website := func(row map[string]any) any {
		if fields, nested := row["fields"].(map[string]any); nested {
			return fields["website"]
		}
		return row["website"]
	}
	made := c.do("POST", records, map[string]any{"name": "Acme", "website": "acme.com"}, 201)
	if got := website(made); got != "https://acme.com" {
		t.Fatalf("made with acme.com: stored %v", got)
	}
	one := records + "/" + made["id"].(string)
	for _, pair := range [][2]string{{"www.acme.com", "https://www.acme.com"}, {"http://acme.com", "http://acme.com"},
		{"https://acme.com/about", "https://acme.com/about"}} {
		typed, want := pair[0], pair[1]
		c.do("PATCH", one, map[string]any{"website": typed}, 200)
		if got := website(c.do("GET", one, nil, 200)); got != want {
			t.Fatalf("typed %s: stored %v, want %s", typed, got, want)
		}
	}
	for _, typed := range []string{"javascript:alert(1)", "javascript://acme.com/%0aalert(1)", "data:text/html,hi", "not an address"} {
		refused := c.do("PATCH", one, map[string]any{"website": typed}, 400)
		if got, _ := refused["error"].(string); got != typed+" is not a web address. Type one like acme.com or https://acme.com." {
			t.Fatalf("typed %s: refusal %q", typed, got)
		}
	}
	// The refused saves left the address alone, and another field still saves.
	c.do("PATCH", one, map[string]any{"phone": "+1 555 0100"}, 200)
	if got := website(c.do("GET", one, nil, 200)); got != "https://acme.com/about" {
		t.Fatalf("after the refusals: %v", got)
	}
}
