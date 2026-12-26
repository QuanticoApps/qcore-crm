package modules_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestExportAllData(t *testing.T) {
	c := signUp(t)
	made := c.do("POST", c.base+"/admin/objects", map[string]any{"name": "projects", "label": "Project"}, 201)
	projects := made["name"].(string)
	c.do("POST", c.base+"/admin/objects/"+projects+"/rules",
		map[string]any{"name": "Named", "actions": []any{map[string]any{"type": "REQUIRE_VALUE", "fields": []string{"name"}}}}, 201)
	// More rows than are read at a time, so the paging is exercised.
	const many = 1203
	for i := 0; i < many; i++ {
		c.do("POST", c.base+"/data/"+projects+"/records", map[string]any{"name": fmt.Sprintf("Project %d", i)}, 201)
	}
	key := c.do("POST", "/v1/auth/keys", map[string]any{"name": "backup"}, 201)["key"].(string)

	fetch := func(method, token, form string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, c.base+"/export", strings.NewReader(form))
		if form != "" {
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		c.handler.ServeHTTP(recorder, request)
		return recorder
	}
	got := fetch("GET", c.token, "")
	if got.Code != 200 {
		t.Fatalf("export: %d %s", got.Code, got.Body.String())
	}
	if name := got.Header().Get("Content-Disposition"); !strings.HasPrefix(name, `attachment; filename="acme-export-20`) || !strings.HasSuffix(name, `.json"`) {
		t.Fatalf("file name: %q", name)
	}
	var file struct {
		Format  string `json:"format"`
		CRM     string `json:"crm"`
		Objects []struct {
			Name   string           `json:"name"`
			Custom bool             `json:"is_custom"`
			Fields []map[string]any `json:"fields"`
			Rules  []map[string]any `json:"rules"`
			Rows   []struct {
				ID     string         `json:"id"`
				Fields map[string]any `json:"fields"`
			} `json:"rows"`
		} `json:"objects"`
		Emails []any `json:"emails"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &file); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if file.Format != "crm-export/1" || file.CRM != "acme" || file.Emails == nil {
		t.Fatalf("head: %+v %v", file.Format, file.CRM)
	}
	rows := map[string]int{}
	for _, o := range file.Objects {
		rows[o.Name] = len(o.Rows)
		if len(o.Fields) == 0 {
			t.Fatalf("%s has no fields", o.Name)
		}
		if o.Name != projects {
			continue
		}
		seen := map[string]bool{}
		for _, row := range o.Rows {
			seen[row.ID] = true
			if row.Fields["created_at"] == nil || row.Fields["updated_at"] == nil || row.Fields["name"] == nil {
				t.Fatalf("row without its values or times: %v", row.Fields)
			}
		}
		if len(seen) != many || !o.Custom || len(o.Rules) != 1 {
			t.Fatalf("projects: %d different rows, custom %v, %d rules", len(seen), o.Custom, len(o.Rules))
		}
	}
	// The sample rows a new CRM starts with are there too.
	if rows["accounts"] != 9 || rows["contacts"] != 6 || rows["tasks"] != 5 {
		t.Fatalf("rows per object: %v", rows)
	}
	for _, secret := range []string{key, c.token, "password_hash", "a long enough passphrase"} {
		if strings.Contains(got.Body.String(), secret) {
			t.Fatalf("the export holds a secret: %q", secret)
		}
	}

	// A key may export, the screen's form may, and nobody else.
	if fetch("GET", key, "").Code != 200 {
		t.Fatal("a key cannot export")
	}
	if form := fetch("POST", "", url.Values{"access_token": {c.token}}.Encode()); form.Code != 200 || form.Body.Len() != got.Body.Len() {
		t.Fatalf("form export: %d, %d bytes, want %d", form.Code, form.Body.Len(), got.Body.Len())
	}
	if fetch("GET", "", "").Code != 401 || fetch("POST", "", "").Code != 401 || fetch("POST", "", "access_token=qs_wrong").Code != 401 {
		t.Fatal("export without sign-in")
	}
	other := client{t: t, handler: c.handler}.do("POST", "/v1/auth/register",
		map[string]any{"email": "other@example.com", "password": "another long passphrase", "org_name": "Other"}, 201)
	if fetch("GET", other["access_token"].(string), "").Code != 401 {
		t.Fatal("another organisation can export this one")
	}

	// A deleted tab is not in the file.
	c.do("DELETE", c.base+"/admin/objects/"+projects, nil, 204)
	if strings.Contains(fetch("GET", c.token, "").Body.String(), "Project 7") {
		t.Fatal("a deleted tab's rows are in the export")
	}
}
