package recordops

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/records"
)

// hook keeps the contact display name, and when a task was completed, on every
// write, whether it comes from a person or from sync.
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
	// An email comes in completed, at its own time.
	if c.Entity == "tasks" && !(c.Op == "create" && mail.Filing(c)) {
		stampCompleted(c)
	}
	return nil
}

// stampCompleted sets the time a task moved to Completed, keeps it while the
// task stays there, and clears it when the task is opened again.
func stampCompleted(c *records.Change) {
	const field = "completed_at"
	was, had := c.Old[field]
	switch {
	case c.New["status"] != objects.StatusCompleted:
		delete(c.New, field)
	case c.Old["status"] != objects.StatusCompleted:
		c.New[field] = time.Now().UTC().Format(time.RFC3339)
	case had:
		c.New[field] = was
	default:
		delete(c.New, field)
	}
}

func fullName(fields map[string]any) string {
	first, _ := fields["first_name"].(string)
	last, _ := fields["last_name"].(string)
	return strings.TrimSpace(first + " " + last)
}
