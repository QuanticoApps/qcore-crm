package records

import (
	"fmt"
	"strconv"
	"strings"
)

// queryColumn is one name a query may search or sort by.
type queryColumn struct {
	expr string // SQL expression reading the field
	kind string // field type, so links sort by name
}

// Filter keeps the rows whose field has the value. Text matches when it
// contains the value, whatever the case; choices, links, dates, numbers,
// ticks and the id must equal it. For a datetime a day alone keeps every row of
// that day, with a time or without. An empty value keeps the rows without one.
type Filter struct {
	Field string
	Value string
	Not   bool // keeps the other rows instead
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// clause is the SQL for one filter over the column it names. Days begin and
// end by the zone.
func (f Filter) clause(column queryColumn, zone string) (string, []any, error) {
	if f.Not {
		f.Not = false
		clause, args, err := f.clause(column, zone)
		return "NOT COALESCE((" + clause + "), 0)", args, err
	}
	switch {
	case f.Value == "":
		return "COALESCE(CAST(" + column.expr + " AS TEXT), '') = ''", nil, nil
	case column.kind == "bool":
		on, err := strconv.ParseBool(f.Value)
		if err != nil {
			return "", nil, fmt.Errorf("filter on %s must be true or false", f.Field)
		}
		if on {
			return column.expr + " = 1", nil, nil
		}
		return "COALESCE(" + column.expr + ", 0) = 0", nil, nil
	case column.kind == "int" || column.kind == "number" || column.kind == "float" || column.kind == "currency":
		number, err := strconv.ParseFloat(f.Value, 64)
		if err != nil {
			return "", nil, fmt.Errorf("filter on %s must be a number", f.Field)
		}
		return column.expr + " = ?", []any{number}, nil
	case column.kind == "datetime":
		if !ValidDatetime(f.Value) {
			return "", nil, fmt.Errorf("filter on %s must be a day, or a time with its zone", f.Field)
		}
		if IsDay(f.Value) {
			return "qcore_day(" + column.expr + ", ?) = ?", []any{zone, f.Value}, nil
		}
		return "qcore_moment(" + column.expr + ", ?) = ?", []any{zone, momentOf(f.Value, zone)}, nil
	case column.kind == "enum" || column.kind == "link" || column.kind == "date" || column.expr == "id":
		return column.expr + " = ?", []any{f.Value}, nil
	}
	return column.expr + ` LIKE ? ESCAPE '\'`, []any{"%" + likeEscaper.Replace(f.Value) + "%"}, nil
}
