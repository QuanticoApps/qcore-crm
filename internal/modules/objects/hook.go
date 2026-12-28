package objects

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/records"
)

// hook applies definitions to every write of a defined entity.
type hook struct{}

func (hook) After(context.Context, *sql.Tx, records.Change) error { return nil }

func (h hook) Before(ctx context.Context, tx *sql.Tx, change *records.Change) error {
	if change.Op == "delete" {
		return nil
	}
	fields, err := loadFields(ctx, tx, change.Entity)
	if err != nil || len(fields) == 0 {
		return err
	}
	create, values, old := change.Op == "create", change.New, change.Old
	if mail.Filing(change) {
		// Nothing asked of what people type holds back an email; its links get their names.
		for _, f := range fields {
			if f.Type == "link" && (create || !same(values[f.Name], old[f.Name])) {
				if err := lookupNames(ctx, tx, f, values, old); err != nil {
					return err
				}
			}
		}
		return nil
	}
	var problems []string
	refuse := func(f Field, format string, args ...any) {
		problems = append(problems, f.Name+": "+fmt.Sprintf(format, args...))
	}
	for _, f := range fields {
		if isSystem(f.Name) {
			continue
		}
		// Forms send "" or null for "no value".
		if v, ok := values[f.Name]; ok && (v == nil || (v == "" && !textual(f.Type))) {
			delete(values, f.Name)
		}
		fallback, hasDefault := defaultFor(f)
		if f.IsReadOnly {
			keepReadOnly(f, values, old, create, fallback, refuse)
		}
		if _, ok := values[f.Name]; !ok && create && hasDefault {
			values[f.Name] = fallback
		}
		value, present := values[f.Name]
		if f.IsRequired && blank(value) && (create || !blank(old[f.Name])) {
			refuse(f, "is required")
		}
		// Limits bind what this write changes, not what was already stored.
		if present && (create || !same(value, old[f.Name])) {
			limits(f, value, refuse)
		}
		if f.Type == "link" && (create || !same(value, old[f.Name])) {
			if err := lookupNames(ctx, tx, f, values, old); err != nil {
				return err
			}
		}
	}
	if len(problems) > 0 {
		return &records.Rejected{Status: 400, Message: "invalid " + change.Entity + ": " + strings.Join(problems, "; "), Details: problems}
	}
	return nil
}

type refusal func(f Field, format string, args ...any)

func keepReadOnly(f Field, values, old map[string]any, create bool, fallback any, refuse refusal) {
	value, present := values[f.Name]
	switch {
	case create:
		if present && !same(value, fallback) {
			refuse(f, "is read-only")
		}
	case !present:
		if previous, had := old[f.Name]; had {
			values[f.Name] = previous
		}
	case !same(value, old[f.Name]):
		refuse(f, "is read-only")
	}
}

func limits(f Field, value any, refuse refusal) {
	if text, ok := value.(string); ok && text != "" {
		if f.MaxLength != nil && utf8.RuneCountInString(text) > *f.MaxLength {
			refuse(f, "is longer than %d characters", *f.MaxLength)
		}
		if f.Pattern != "" {
			if matched, err := regexp.MatchString(f.Pattern, text); err != nil || !matched {
				refuse(f, "does not match the required pattern")
			}
		}
		if f.Type == "enum" && len(f.Options) > 0 && !slices.Contains(f.Options, text) {
			refuse(f, "%q is not an option", text)
		}
	}
	if n, ok := number(value); ok {
		if f.MinValue != nil && n < *f.MinValue {
			refuse(f, "is below %v", *f.MinValue)
		}
		if f.MaxValue != nil && n > *f.MaxValue {
			refuse(f, "is above %v", *f.MaxValue)
		}
	}
}

func blank(value any) bool { return value == nil || value == "" }

func same(a, b any) bool {
	left, err1 := json.Marshal(a)
	right, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(left) == string(right)
}

// lookupNames keeps the display name next to a lookup.
func lookupNames(ctx context.Context, tx *sql.Tx, f Field, values, old map[string]any) error {
	key := lookupNameField(f.Name)
	id, _ := values[f.Name].(string)
	if id == "" {
		delete(values, key)
		return nil
	}
	target, found, err := loadObject(ctx, tx, f.LinkEntity)
	if err != nil {
		return err
	}
	parts := []string{"name"}
	if found {
		parts = strings.Split(target.DisplayField, ",")
	}
	record, found, err := records.GetInTx(ctx, tx, f.LinkEntity, id)
	if err != nil {
		return err
	}
	if !found {
		return &records.Rejected{Status: 400, Message: f.Name + ": no such record in " + f.LinkEntity}
	}
	var words []string
	for _, part := range parts {
		if word, ok := record.Fields[part].(string); ok && word != "" {
			words = append(words, word)
		}
	}
	values[key] = strings.Join(words, " ")
	return nil
}
