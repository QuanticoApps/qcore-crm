package recordops

import (
	"context"
	"database/sql"
	"strings"

	"github.com/fastcrm/qcore/internal/records"
)

// hook keeps the contact display name on every write, whether it comes from a
// person or from sync.
type hook struct{}

func (hook) After(context.Context, *sql.Tx, records.Change) error { return nil }

func (hook) Before(ctx context.Context, tx *sql.Tx, c *records.Change) error {
	if c.New == nil {
		return nil
	}
	if c.Entity == "contacts" {
		// Fill a missing name, and keep a filled-in one up to date. A name
		// someone chose stays.
		name, _ := c.New["name"].(string)
		old, _ := c.Old["name"].(string)
		if full := fullName(c.New); full != "" && (name == "" || (name == old && old == fullName(c.Old))) {
			c.New["name"] = full
		}
	}
	return nil
}

func fullName(fields map[string]any) string {
	first, _ := fields["first_name"].(string)
	last, _ := fields["last_name"].(string)
	return strings.TrimSpace(first + " " + last)
}
