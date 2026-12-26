package objects

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/fastcrm/qcore/internal/platform"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// snake turns camelCase into snake_case (sicCode -> sic_code).
func snake(name string) string {
	runes := []rune(name)
	var out strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			afterLower := i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			endsAcronym := i > 0 && unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if afterLower || endsAcronym {
				out.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		out.WriteRune(r)
	}
	return out.String()
}

func pluralize(word string) string {
	switch {
	case word == "":
		return word
	case len(word) > 1 && strings.HasSuffix(word, "y") && !strings.ContainsRune("aeiou", rune(word[len(word)-2])):
		return word[:len(word)-1] + "ies"
	case strings.HasSuffix(word, "s"), strings.HasSuffix(word, "x"), strings.HasSuffix(word, "z"),
		strings.HasSuffix(word, "ch"), strings.HasSuffix(word, "sh"):
		return word + "es"
	}
	return word + "s"
}

// entityName maps a singular name (ProjectTask) to the entity name
// (quote_line_items). A name with no capitals is taken as already an entity name.
func entityName(name string) string {
	if strings.IndexFunc(name, unicode.IsUpper) < 0 {
		return name
	}
	return pluralize(snake(name))
}

// custom marks a name a person made: it starts with "c_", so it can be told
// from a built-in name at a glance and can never clash with one added later.
// cIndustry and c_industry both arrive here as c_industry and are left alone.
func custom(name string) string {
	if strings.HasPrefix(name, "c_") {
		return name
	}
	return "c_" + name
}

// lookupNameField is the display-name companion of a lookup field.
func lookupNameField(field string) string { return strings.TrimSuffix(field, "_id") + "_name" }

func pathEntity(r *platform.Request) (string, error) {
	name := entityName(r.PathValue("entity"))
	if !identifier.MatchString(name) || strings.Contains(name, "__") {
		return "", platform.BadRequest("invalid object name")
	}
	return name, nil
}

func newID() string {
	raw := make([]byte, 9)
	_, _ = rand.Read(raw) // never fails on supported platforms
	return hex.EncodeToString(raw)
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
