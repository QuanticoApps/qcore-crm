package objects

import (
	"encoding/json"
	"strconv"
)

// Object is one entry of the object catalog.
type Object struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Label        string   `json:"label"`
	LabelPlural  string   `json:"label_plural"`
	IsCustom     bool     `json:"is_custom"`
	DisplayField string   `json:"display_field"` // comma separated field names
	SearchFields []string `json:"search_fields"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

// Field is one field definition.
type Field struct {
	ID           string     `json:"id"`
	Entity       string     `json:"entity"`
	Name         string     `json:"name"`
	Label        string     `json:"label"`
	Type         string     `json:"type"`
	IsRequired   bool       `json:"is_required"`
	IsReadOnly   bool       `json:"is_read_only"`
	IsCustom     bool       `json:"is_custom"`
	DefaultValue flexString `json:"default_value,omitempty"`
	Options      []string   `json:"options,omitempty"`
	MaxLength    *int       `json:"max_length,omitempty"`
	MinValue     *float64   `json:"min_value,omitempty"`
	MaxValue     *float64   `json:"max_value,omitempty"`
	Pattern      string     `json:"pattern,omitempty"`
	LinkEntity   string     `json:"link_entity,omitempty"`
	SortOrder    int        `json:"sort_order"`
	CreatedAt    string     `json:"created_at,omitempty"`
	UpdatedAt    string     `json:"updated_at,omitempty"`
	// Set only on the synthetic display-name field of a lookup.
	IsVirtual   bool   `json:"is_virtual"`
	DerivedFrom string `json:"derived_from,omitempty"`
}

// fieldTypes are the kinds a field can be.
var fieldTypes = []string{"varchar", "text", "int", "float", "currency", "bool", "date", "datetime",
	"email", "phone", "url", "enum", "link"}

// flexString accepts a string, number or boolean default.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch v := value.(type) {
	case nil:
		*f = ""
	case string:
		*f = flexString(v)
	case float64:
		*f = flexString(strconv.FormatFloat(v, 'f', -1, 64))
	case bool:
		*f = flexString(strconv.FormatBool(v))
	default:
		*f = flexString(data)
	}
	return nil
}
