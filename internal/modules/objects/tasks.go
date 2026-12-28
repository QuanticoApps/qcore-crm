package objects

import (
	"context"
	"database/sql"
	"slices"

	"github.com/fastcrm/qcore/internal/mail"
)

// addedToTasks are the built-in fields Tasks got after its first version.
var addedToTasks = []string{"type", "completed_at", mail.From, mail.To}

// EarlierStatus is what each status Tasks no longer has became.
var EarlierStatus = map[string]string{"In Progress": StatusOpen, "Done": StatusCompleted}

// keptChoices are the choices of a field that the CRM itself reads and writes.
func keptChoices(f Field) []string {
	switch f.Entity + "." + f.Name {
	case "tasks.type":
		return []string{TypeEmail, TypeEvent, TypeTask}
	case "tasks.status":
		return []string{StatusOpen, StatusCompleted}
	}
	return nil
}

// carryTasks gives tasks made by an earlier version a type and one of today's
// statuses. Choices the owner added to Status stay. When a task was finished was
// never kept, so an old finished task gets no completed time. Changing the form
// is not an edit: Last modified and the history stay as they were.
func carryTasks(ctx context.Context, tx *sql.Tx) error {
	fields, err := loadFields(ctx, tx, "tasks")
	if err != nil {
		return err
	}
	for i := range fields {
		f := &fields[i]
		if f.Name != "status" || f.IsCustom {
			continue
		}
		choices := []string{StatusOpen, StatusCompleted}
		for _, choice := range f.Options {
			if _, gone := EarlierStatus[choice]; !gone && !slices.Contains(choices, choice) {
				choices = append(choices, choice)
			}
		}
		f.Options = choices
		if now, gone := EarlierStatus[string(f.DefaultValue)]; gone {
			f.DefaultValue = flexString(now)
		}
	}
	fields = placeAfter(placeAfter(fields, "type", "name"), "completed_at", "due_date")
	if err := saveInOrder(ctx, tx, fields); err != nil {
		return err
	}
	for was, now := range EarlierStatus {
		if _, err := tx.ExecContext(ctx, `UPDATE r_tasks SET f_status = ?2 WHERE f_status = ?1`, was, now); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE r_tasks SET f_type = ? WHERE f_type IS NULL`, TypeTask)
	return err
}

// placeEmailFields puts who an email is from and to beside a task's type.
func placeEmailFields(ctx context.Context, tx *sql.Tx) error {
	fields, err := loadFields(ctx, tx, "tasks")
	if err != nil {
		return err
	}
	return saveInOrder(ctx, tx, placeAfter(placeAfter(fields, mail.From, "type"), mail.To, mail.From))
}

func saveInOrder(ctx context.Context, tx *sql.Tx, fields []Field) error {
	for i, f := range fields {
		if f.Name != "created_at" && f.Name != "updated_at" { // these two stay last
			f.SortOrder = i + 1
		}
		if err := saveField(ctx, tx, f); err != nil {
			return err
		}
	}
	return nil
}

// placeAfter moves one field to just behind another.
func placeAfter(fields []Field, name, after string) []Field {
	from := slices.IndexFunc(fields, func(f Field) bool { return f.Name == name })
	if from < 0 {
		return fields
	}
	moved := fields[from]
	fields = slices.Delete(slices.Clone(fields), from, from+1)
	to := slices.IndexFunc(fields, func(f Field) bool { return f.Name == after })
	return slices.Insert(fields, to+1, moved)
}
