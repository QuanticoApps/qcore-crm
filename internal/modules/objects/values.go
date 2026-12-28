package objects

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/fastcrm/qcore/internal/records"
)

var (
	emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	phonePattern = regexp.MustCompile(`^[+()\-.\d\s]+$`)
)

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

// textual reports whether "" is a meaningful value for the type.
func textual(kind string) bool { return kind == "varchar" || kind == "text" || kind == "string" }

// fits mirrors the core schema's type check (records does not export it), so
// bad defaults and incompatible existing data are refused up front.
func fits(kind string, value any) bool {
	text, isText := value.(string)
	switch kind {
	case "int":
		n, ok := number(value)
		return ok && n == math.Trunc(n)
	case "number", "float", "currency":
		_, ok := number(value)
		return ok
	case "bool":
		_, ok := value.(bool)
		return ok
	}
	if !isText {
		return false
	}
	switch kind {
	case "email":
		return emailPattern.MatchString(text)
	case "phone":
		return phonePattern.MatchString(text)
	case "url":
		parsed, err := url.Parse(text)
		return err == nil && parsed.Scheme != "" && parsed.Host != ""
	case "date":
		_, err := time.Parse("2006-01-02", text)
		return err == nil
	case "datetime":
		return records.ValidDatetime(text)
	}
	return true
}

// defaultFor is the value a new record gets when the field is left out.
func defaultFor(f Field) (any, bool) {
	if f.DefaultValue == "" {
		return nil, false
	}
	return parseValue(f.Type, string(f.DefaultValue))
}

// parseValue reads a default written as text into the field's JSON shape.
func parseValue(kind, text string) (any, bool) {
	var value any = text
	switch kind {
	case "int", "float", "currency":
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, false
		}
		value = n
	case "bool":
		b, err := strconv.ParseBool(text)
		if err != nil {
			return nil, false
		}
		value = b
	}
	return value, fits(kind, value)
}
