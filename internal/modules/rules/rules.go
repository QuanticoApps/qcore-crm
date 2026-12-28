// Package rules is validation rules: conditions checked on every save of a
// record, whether it comes from a person or from sync.
package rules

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// Condition is one comparison in a validation rule.
type Condition struct {
	FieldName string   `json:"field_name"`
	Operator  string   `json:"operator"`
	Value     any      `json:"value,omitempty"`
	Values    []string `json:"values,omitempty"` // IN, NOT_IN
	Zone      string   `json:"zone,omitempty"`   // whose days a day in Value or Values means; UTC when empty
}

// Action is what a matched rule enforces: BLOCK_SAVE, LOCK_FIELDS,
// REQUIRE_VALUE or ENFORCE_VALUE.
type Action struct {
	Type         string   `json:"type"`
	Fields       []string `json:"fields,omitempty"`     // LOCK_FIELDS, REQUIRE_VALUE
	FieldName    string   `json:"field_name,omitempty"` // ENFORCE_VALUE
	Value        any      `json:"value,omitempty"`
	Zone         string   `json:"zone,omitempty"`          // as in Condition
	ErrorMessage string   `json:"error_message,omitempty"` // {{field}}, {{value}}
}

// Rule is one validation rule of an object.
type Rule struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Entity          string      `json:"entity"`
	Enabled         bool        `json:"enabled"`
	TriggerOnCreate bool        `json:"trigger_on_create"`
	TriggerOnUpdate bool        `json:"trigger_on_update"`
	ConditionLogic  string      `json:"condition_logic"` // AND | OR
	Conditions      []Condition `json:"conditions"`      // none means always
	Actions         []Action    `json:"actions"`
	CreatedAt       string      `json:"created_at"`
}

// FieldError is one refusal reported to the caller.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	RuleID  string `json:"rule_id"`
}

func (rule *Rule) applies(operation string) bool {
	switch operation {
	case "CREATE":
		return rule.TriggerOnCreate
	case "UPDATE":
		return rule.TriggerOnUpdate
	}
	return false
}

var operators = []string{"EQUALS", "NOT_EQUALS", "IN", "NOT_IN", "IS_EMPTY", "IS_NOT_EMPTY", "GREATER_THAN",
	"LESS_THAN", "GREATER_EQUAL", "LESS_EQUAL", "CHANGED", "CHANGED_TO", "CHANGED_FROM", "IS_TRUE", "IS_FALSE",
	"CONTAINS", "STARTS_WITH", "ENDS_WITH"}

// check refuses a rule that could never work, or would refuse every save
// because it names something that does not exist.
func check(rule *Rule, fields []objects.Field) error {
	rule.ConditionLogic = strings.ToUpper(rule.ConditionLogic)
	switch {
	case strings.TrimSpace(rule.Name) == "":
		return platform.BadRequest("name is required")
	case rule.ConditionLogic != "AND" && rule.ConditionLogic != "OR":
		return platform.BadRequest("condition_logic must be AND or OR")
	case len(rule.Actions) == 0:
		return platform.BadRequest("a rule needs an action")
	case !rule.TriggerOnCreate && !rule.TriggerOnUpdate:
		return platform.BadRequest("a rule must run on create or on update")
	}
	kind := func(name string) (string, error) {
		for _, f := range fields {
			if f.Name == name && !f.IsReadOnly {
				return f.Type, nil
			}
		}
		return "", platform.BadRequest("unknown field %q", name)
	}
	for _, c := range rule.Conditions {
		if !slices.Contains(operators, c.Operator) {
			return platform.BadRequest("unknown operator %q", c.Operator)
		}
		if _, ok := records.Zone(c.Zone); !ok {
			return platform.BadRequest("unknown time zone %q", c.Zone)
		}
		of, err := kind(c.FieldName)
		if err != nil {
			return err
		}
		ordered := strings.HasPrefix(c.Operator, "GREATER") || strings.HasPrefix(c.Operator, "LESS")
		if ordered && of != "int" && of != "float" && of != "currency" {
			return platform.BadRequest("%s only compares numbers, and %q is not one", c.Operator, c.FieldName)
		}
	}
	for _, a := range rule.Actions {
		if _, ok := records.Zone(a.Zone); !ok {
			return platform.BadRequest("unknown time zone %q", a.Zone)
		}
		var named []string
		switch a.Type {
		case "BLOCK_SAVE":
		case "REQUIRE_VALUE", "LOCK_FIELDS":
			if len(a.Fields) == 0 {
				return platform.BadRequest("%s needs fields", a.Type)
			}
			named = a.Fields
		case "ENFORCE_VALUE":
			if a.Value == nil {
				return platform.BadRequest("ENFORCE_VALUE needs a value")
			}
			named = []string{a.FieldName}
		default:
			return platform.BadRequest("unknown action %q", a.Type)
		}
		for _, name := range named {
			if _, err := kind(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// uses reports whether the rule names the field.
func (rule *Rule) uses(field string) bool {
	return slices.ContainsFunc(rule.Conditions, func(c Condition) bool { return c.FieldName == field }) ||
		slices.ContainsFunc(rule.Actions, func(a Action) bool { return a.FieldName == field || slices.Contains(a.Fields, field) })
}

// list returns an object's rules, oldest first.
func list(ctx context.Context, tx *sql.Tx, entity string) ([]Rule, error) {
	rows, err := tx.QueryContext(ctx, `SELECT doc FROM m_rules WHERE entity = ? ORDER BY rowid`, entity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var doc string
		var rule Rule
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(doc), &rule); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func find(ctx context.Context, tx *sql.Tx, entity, id string) (Rule, error) {
	var rule Rule
	var doc string
	err := tx.QueryRowContext(ctx, `SELECT doc FROM m_rules WHERE entity = ? AND id = ?`, entity, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return rule, platform.NotFound("rule not found")
	}
	if err != nil {
		return rule, err
	}
	return rule, json.Unmarshal([]byte(doc), &rule)
}

// save creates (id "") or overlays the request body on an existing rule.
func save(r *platform.Request, id string) (Rule, error) {
	ctx, entity := r.Context(), r.PathValue("entity")
	var body json.RawMessage
	if err := r.Decode(&body); err != nil {
		return Rule{}, err
	}
	rule := Rule{Enabled: true, TriggerOnCreate: true, TriggerOnUpdate: true, ConditionLogic: "AND",
		Conditions: []Condition{}}
	err := r.Tenant.DB.Update(ctx, func(tx *sql.Tx) error {
		fields, ok, err := objects.Fields(ctx, tx, entity)
		if err != nil {
			return err
		}
		if !ok {
			return platform.NotFound("object not found")
		}
		if id != "" {
			if rule, err = find(ctx, tx, entity, id); err != nil {
				return err
			}
		}
		old := rule
		// Decode into fresh lists so an omitted list keeps the stored one.
		rule.Conditions, rule.Actions = nil, nil
		if err := json.Unmarshal(body, &rule); err != nil {
			return platform.BadRequest("invalid rule: %v", err)
		}
		if rule.Conditions == nil {
			rule.Conditions = old.Conditions
		}
		if rule.Actions == nil {
			rule.Actions = old.Actions
		}
		rule.ID, rule.Entity, rule.CreatedAt = old.ID, entity, old.CreatedAt
		if id == "" {
			b := make([]byte, 10)
			_, _ = rand.Read(b) // never fails on supported platforms
			rule.ID, rule.CreatedAt = "vr_"+hex.EncodeToString(b), time.Now().UTC().Format(time.RFC3339)
		}
		if err := check(&rule, fields); err != nil {
			return err
		}
		doc, err := json.Marshal(rule)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO m_rules (id, entity, doc) VALUES (?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET doc = excluded.doc`, rule.ID, entity, string(doc))
		return err
	})
	return rule, err
}

// Register adds the module to the app.
func Register(app *platform.App) {
	app.TenantTables(`CREATE TABLE IF NOT EXISTS m_rules (id TEXT PRIMARY KEY, entity TEXT NOT NULL, doc TEXT NOT NULL)`)
	app.Hook(func(*platform.Tenant) records.Hook { return hook{} })
	app.Once("rules on task statuses", carryStatuses)
	app.GuardField(func(ctx context.Context, tx *sql.Tx, entity, field string) error {
		rules, err := list(ctx, tx, entity)
		for _, rule := range rules {
			if rule.uses(field) {
				return platform.Conflict("the rule %q uses this field; delete the rule first", rule.Name)
			}
		}
		return err
	})
	// Rules follow an object or a field to its new name.
	app.OnRename(func(ctx context.Context, tx *sql.Tx, rename platform.Rename) error {
		rules, err := list(ctx, tx, rename.Entity)
		if err != nil {
			return err
		}
		swap := func(name *string) {
			if *name == rename.Field {
				*name = rename.To
			}
		}
		for _, rule := range rules {
			if rename.Field == "" {
				rule.Entity = rename.To
			} else {
				for i := range rule.Conditions {
					swap(&rule.Conditions[i].FieldName)
				}
				for i := range rule.Actions {
					swap(&rule.Actions[i].FieldName)
					for j := range rule.Actions[i].Fields {
						swap(&rule.Actions[i].Fields[j])
					}
				}
			}
			doc, err := json.Marshal(rule)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE m_rules SET entity = ?, doc = ? WHERE id = ?`, rule.Entity, string(doc), rule.ID); err != nil {
				return err
			}
		}
		return nil
	})
	// A deleted object takes its rules with it.
	app.OnObject(func(ctx context.Context, t *platform.Tenant, event platform.ObjectEvent) error {
		if !event.Deleted {
			return nil
		}
		return t.DB.Update(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM m_rules WHERE entity = ?`, event.Name)
			return err
		})
	})

	handle := func(method, path string, handler platform.Handler) {
		app.Handle(method, "/admin/objects/{entity}/rules"+path, platform.SignedIn, handler)
	}
	handle("GET", "", func(r *platform.Request) (any, error) {
		var out []Rule
		err := r.Tenant.DB.View(r.Context(), func(tx *sql.Tx) (err error) {
			out, err = list(r.Context(), tx, r.PathValue("entity"))
			return err
		})
		return map[string]any{"rules": out}, err
	})
	handle("POST", "", func(r *platform.Request) (any, error) {
		rule, err := save(r, "")
		return platform.Status{Code: 201, Body: rule}, err
	})
	handle("PATCH", "/{id}", func(r *platform.Request) (any, error) { return save(r, r.PathValue("id")) })
	handle("DELETE", "/{id}", func(r *platform.Request) (any, error) {
		err := r.Tenant.DB.Update(r.Context(), func(tx *sql.Tx) error {
			if _, err := find(r.Context(), tx, r.PathValue("entity"), r.PathValue("id")); err != nil {
				return err
			}
			_, err := tx.ExecContext(r.Context(), `DELETE FROM m_rules WHERE id = ?`, r.PathValue("id"))
			return err
		})
		return platform.Status{Code: 204}, err
	})
}

// hook refuses writes that break a rule.
type hook struct{}

func (hook) After(context.Context, *sql.Tx, records.Change) error { return nil }

func (hook) Before(ctx context.Context, tx *sql.Tx, change *records.Change) error {
	if mail.Filing(change) {
		return nil
	}
	rules, err := list(ctx, tx, change.Entity)
	if err != nil || len(rules) == 0 {
		return err
	}
	errs := evaluate(rules, strings.ToUpper(change.Op), change.Old, change.New)
	if len(errs) == 0 {
		return nil
	}
	reasons := make([]string, len(errs))
	for i, e := range errs {
		reasons[i] = e.Message
		if e.Field != "_form" {
			reasons[i] = e.Field + ": " + e.Message
		}
	}
	return &records.Rejected{Status: 422, Message: strings.Join(reasons, "; "), Details: map[string]any{"field_errors": errs}}
}
