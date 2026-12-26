package records

import "context"

// System audit fields stamped by the core on every write. Callers can never
// set them: stamped values overwrite anything a client sends, and created_*
// are pinned to the first write forever.
const (
	FieldCreatedAt = "created_at"
	FieldCreatedBy = "created_by"
	FieldUpdatedAt = "updated_at"
	FieldUpdatedBy = "updated_by"
)

type actorKey struct{}

// WithActor records who is writing, for created_by and updated_by.
func WithActor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, actorKey{}, name)
}

// actorFromContext resolves the write actor: the signed-in person when there
// is one, otherwise the event source.
func actorFromContext(ctx context.Context, fallback string) string {
	if name, _ := ctx.Value(actorKey{}).(string); name != "" {
		return name
	}
	return fallback
}

func isSystemField(name string) bool {
	switch name {
	case FieldCreatedAt, FieldCreatedBy, FieldUpdatedAt, FieldUpdatedBy:
		return true
	}
	return false
}

// stampAuditFields overwrites caller input with system truth. created_* pin
// to the original write (preserved from oldFields); updated_* always refresh.
func stampAuditFields(ctx context.Context, fields, oldFields map[string]any, source, now string) {
	actor := actorFromContext(ctx, source)
	if oldFields != nil {
		if value, ok := oldFields[FieldCreatedAt]; ok {
			fields[FieldCreatedAt] = value
		} else {
			fields[FieldCreatedAt] = now
		}
		if value, ok := oldFields[FieldCreatedBy]; ok {
			fields[FieldCreatedBy] = value
		} else {
			fields[FieldCreatedBy] = actor
		}
	} else {
		fields[FieldCreatedAt] = now
		fields[FieldCreatedBy] = actor
	}
	fields[FieldUpdatedAt] = now
	fields[FieldUpdatedBy] = actor
}
