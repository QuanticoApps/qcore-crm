package rules

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/fastcrm/qcore/internal/records"
)

// text renders a value for comparison. Numbers print in plain notation so a
// stored integer and the same number from a request compare equal.
func text(value any) string {
	switch v := value.(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	}
	return fmt.Sprintf("%v", value)
}

func equal(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return text(a) == text(b)
}

// is reports whether a stored value is the one a rule names. For a day and time
// a rule may name the day alone, which holds for any time on it.
func is(stored, named any, zone string) bool {
	at, isText := stored.(string)
	want, wantText := named.(string)
	if isText && wantText && records.ValidDatetime(at) && records.ValidDatetime(want) {
		return records.SameDatetime(at, want, zone)
	}
	return equal(stored, named)
}

func toFloat(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int32:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

func isEmpty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	}
	return false
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		lower := strings.ToLower(v)
		return lower == "true" || lower == "1" || lower == "yes"
	}
	return toFloat(value) != 0
}
