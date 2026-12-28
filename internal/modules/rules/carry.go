package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/modules/objects"
)

// carryStatuses moves rules on a task's status to the names statuses have
// today. A rule that would now also hold for other tasks, or never, because a
// status it named is part of another one, is turned off and says so in its name.
func carryStatuses(ctx context.Context, tx *sql.Tx) error {
	all, err := list(ctx, tx, "tasks")
	if err != nil {
		return err
	}
	for _, rule := range all {
		if !rule.uses("status") {
			continue
		}
		exact := true
		for i := range rule.Conditions {
			if rule.Conditions[i].FieldName == "status" {
				exact = rule.Conditions[i].carry() && exact
			}
		}
		for i := range rule.Actions {
			if a := &rule.Actions[i]; a.FieldName == "status" {
				var same bool
				a.Value, same = carried(a.Value)
				exact = exact && same
			}
		}
		if rule.Enabled && !exact {
			rule.Enabled = false
			rule.Name += " (turned off: task statuses are now Open and Completed)"
		}
		doc, err := json.Marshal(rule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE m_rules SET doc = ? WHERE id = ?`, string(doc), rule.ID); err != nil {
			return err
		}
	}
	return nil
}

// carried is today's name of a status, and whether it means the same tasks. In
// Progress became part of Open.
func carried(value any) (any, bool) {
	was, _ := value.(string)
	if now, gone := objects.EarlierStatus[was]; gone {
		return now, now == objects.StatusCompleted
	}
	return value, true
}

// carry rewrites one condition on the status and reports whether it still
// means what it did.
func (c *Condition) carry() bool {
	switch c.Operator {
	case "IN", "NOT_IN":
		listed, exact := slices.Contains(c.Values, objects.StatusOpen), true
		var values []string
		for _, value := range c.Values {
			now, same := carried(value)
			exact = exact && (same || listed)
			if name := now.(string); !slices.Contains(values, name) {
				values = append(values, name)
			}
		}
		c.Values = values
		return exact
	case "CONTAINS", "STARTS_WITH", "ENDS_WITH":
		// Part of a name, whatever its capitals.
		part := strings.ToLower(text(c.Value))
		for was, now := range objects.EarlierStatus {
			if part == strings.ToLower(was) {
				c.Value = now
				return now == objects.StatusCompleted
			}
		}
		for was := range objects.EarlierStatus {
			if (Condition{FieldName: "s", Operator: c.Operator, Value: part}).holds("", nil, map[string]any{"s": was}) {
				return false
			}
		}
		return true
	case "EQUALS", "NOT_EQUALS", "CHANGED_TO", "CHANGED_FROM":
		var exact bool
		c.Value, exact = carried(c.Value)
		return exact
	}
	return true
}
