package rules

import (
	"slices"
	"strings"
)

// matches reports whether the rule's conditions hold. No conditions always match.
func (rule *Rule) matches(operation string, old, new map[string]any) bool {
	if len(rule.Conditions) == 0 {
		return true
	}
	or := strings.EqualFold(rule.ConditionLogic, "OR")
	for _, condition := range rule.Conditions {
		if condition.holds(operation, old, new) == or {
			return or
		}
	}
	return !or
}

func (c Condition) holds(operation string, old, new map[string]any) bool {
	before, current := old[c.FieldName], new[c.FieldName]
	changed := operation == "UPDATE" && !equal(before, current)
	lower := func(v any) string { return strings.ToLower(text(v)) }
	stringly := current != nil && c.Value != nil
	listed := func() bool {
		return slices.ContainsFunc(c.Values, func(value string) bool { return is(text(current), value, c.Zone) })
	}
	switch c.Operator {
	case "EQUALS":
		return is(current, c.Value, c.Zone)
	case "NOT_EQUALS":
		return !is(current, c.Value, c.Zone)
	case "IN":
		return current != nil && listed()
	case "NOT_IN":
		return current == nil || !listed()
	case "IS_EMPTY":
		return isEmpty(current)
	case "IS_NOT_EMPTY":
		return !isEmpty(current)
	case "GREATER_THAN":
		return !isEmpty(current) && toFloat(current) > toFloat(c.Value)
	case "LESS_THAN":
		return !isEmpty(current) && toFloat(current) < toFloat(c.Value)
	case "GREATER_EQUAL":
		return !isEmpty(current) && toFloat(current) >= toFloat(c.Value)
	case "LESS_EQUAL":
		return !isEmpty(current) && toFloat(current) <= toFloat(c.Value)
	case "CHANGED":
		return changed
	case "CHANGED_TO":
		return changed && is(current, c.Value, c.Zone)
	case "CHANGED_FROM":
		return changed && is(before, c.Value, c.Zone)
	case "IS_TRUE":
		return truthy(current)
	case "IS_FALSE":
		return !truthy(current)
	case "CONTAINS":
		return stringly && strings.Contains(lower(current), lower(c.Value))
	case "STARTS_WITH":
		return stringly && strings.HasPrefix(lower(current), lower(c.Value))
	case "ENDS_WITH":
		return stringly && strings.HasSuffix(lower(current), lower(c.Value))
	}
	return false
}

// violations runs the rule's actions.
func (rule *Rule) violations(operation string, old, new map[string]any) []FieldError {
	var out []FieldError
	add := func(field, message, fallback string) {
		if message == "" {
			message = fallback
		}
		message = strings.ReplaceAll(message, "{{field}}", field)
		out = append(out, FieldError{Field: field, Message: message, RuleID: rule.ID})
	}
	for _, action := range rule.Actions {
		switch action.Type {
		case "BLOCK_SAVE":
			message := action.ErrorMessage
			if message == "" {
				message = "This operation is not allowed"
			}
			out = append(out, FieldError{Field: "_form", Message: message, RuleID: rule.ID})
		case "LOCK_FIELDS":
			if operation != "UPDATE" {
				continue
			}
			for _, field := range action.Fields {
				if !equal(old[field], new[field]) {
					add(field, action.ErrorMessage, "This field cannot be modified")
				}
			}
		case "REQUIRE_VALUE":
			for _, field := range action.Fields {
				if isEmpty(new[field]) {
					add(field, action.ErrorMessage, "This field is required")
				}
			}
		case "ENFORCE_VALUE":
			if action.FieldName != "" && action.Value != nil && !is(new[action.FieldName], action.Value, action.Zone) {
				message := strings.ReplaceAll(action.ErrorMessage, "{{value}}", text(action.Value))
				add(action.FieldName, message, "This field must be set to "+text(action.Value))
			}
		}
	}
	return out
}

// evaluate applies the enabled rules in order and returns every refusal.
func evaluate(rules []Rule, operation string, old, new map[string]any) (errs []FieldError) {
	for _, rule := range rules {
		if !rule.Enabled || !rule.applies(operation) || !rule.matches(operation, old, new) {
			continue
		}
		errs = append(errs, rule.violations(operation, old, new)...)
	}
	return errs
}
