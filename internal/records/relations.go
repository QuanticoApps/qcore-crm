package records

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/rstore"
)

var ErrRelationViolation = errors.New("relation violation")
var ErrDeleteProtected = errors.New("delete protected")

type RelationDefinition struct {
	Entity       string    `json:"entity"`
	Field        string    `json:"field"`
	TargetEntity string    `json:"target_entity"`
	CreatedAt    time.Time `json:"created_at"`
}

type RecordReference struct {
	Entity string `json:"entity"`
	ID     string `json:"id"`
	Field  string `json:"field"`
}

// Relation definitions live in the relations table. Reference lookups use
// the referencing field's real column (or the overflow JSON extraction),
// so no separate index maintenance is needed.

func scanRelationDefinitionsForEntity(ctx context.Context, tx *sql.Tx, entity string) ([]RelationDefinition, error) {
	definitions := []RelationDefinition{}
	rows, err := tx.QueryContext(ctx, `SELECT entity, field, target_entity FROM relations WHERE entity = ? ORDER BY field`, entity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var definition RelationDefinition
		if err := rows.Scan(&definition.Entity, &definition.Field, &definition.TargetEntity); err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	return definitions, rows.Err()
}

func scanRelationDefinitionsTargetingEntity(ctx context.Context, tx *sql.Tx, targetEntity string) ([]RelationDefinition, error) {
	definitions := []RelationDefinition{}
	rows, err := tx.QueryContext(ctx, `SELECT entity, field, target_entity FROM relations WHERE target_entity = ? ORDER BY entity, field`, targetEntity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var definition RelationDefinition
		if err := rows.Scan(&definition.Entity, &definition.Field, &definition.TargetEntity); err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	return definitions, rows.Err()
}

func (s *Service) RegisterRelation(ctx context.Context, entity, field, targetEntity string) error {
	if entity == "" || field == "" || targetEntity == "" {
		return fmt.Errorf("register relation: entity, field, and target_entity must not be empty")
	}
	if _, err := s.RegisterIndex(ctx, entity, field); err != nil {
		return err
	}
	return s.store.Update(ctx, func(tx *sql.Tx) error {
		var existingTarget string
		err := tx.QueryRowContext(ctx,
			`SELECT target_entity FROM relations WHERE entity = ? AND field = ?`, entity, field).Scan(&existingTarget)
		if err == sql.ErrNoRows {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO relations (entity, field, target_entity) VALUES (?, ?, ?)`, entity, field, targetEntity)
			return err
		}
		if err != nil {
			return err
		}
		if existingTarget != targetEntity {
			return fmt.Errorf("register relation: %s/%s already targets %s", entity, field, existingTarget)
		}
		return nil
	})
}

// fieldSQLTarget renders the SQL expression for a field: its real column
// when declared in the schema, else the JSON extraction out of _extra.
func fieldSQLTarget(ctx context.Context, tx *sql.Tx, entity, field string) (string, error) {
	column, err := rstore.ColumnName(field)
	if err != nil {
		return "", err
	}
	schema, hasSchema, err := loadSchemaInTransaction(ctx, tx, entity)
	if err != nil {
		return "", err
	}
	if _, declared := schema.Fields[field]; declared && hasSchema {
		return `"` + column + `"`, nil
	}
	return `json_extract(_extra, '$.` + field + `')`, nil
}

func relationIndexLookupIDs(ctx context.Context, tx *sql.Tx, definition RelationDefinition, targetID string) ([]string, error) {
	table, err := rstore.TableName(definition.Entity)
	if err != nil {
		return nil, err
	}
	target, err := fieldSQLTarget(ctx, tx, definition.Entity, definition.Field)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM "`+table+`" WHERE `+target+` = ? ORDER BY id`, targetID)
	if err != nil {
		if isMissingTable(err) {
			return ids, nil
		}
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func findRecordReferencesInTransaction(ctx context.Context, tx *sql.Tx, targetEntity, targetID string) ([]RecordReference, error) {
	definitions, err := scanRelationDefinitionsTargetingEntity(ctx, tx, targetEntity)
	if err != nil {
		return nil, err
	}
	references := []RecordReference{}
	for _, definition := range definitions {
		ids, err := relationIndexLookupIDs(ctx, tx, definition, targetID)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			referencingRecord, found, err := readRow(ctx, tx, definition.Entity, id)
			if err != nil {
				return nil, err
			}
			if !found {
				continue
			}
			value, present := referencingRecord.Fields[definition.Field]
			if !present {
				continue
			}
			referencedID, isString := value.(string)
			if isString && referencedID == targetID {
				references = append(references, RecordReference{Entity: definition.Entity, ID: id, Field: definition.Field})
			}
		}
	}
	return references, nil
}

func enforceRelationReferences(ctx context.Context, tx *sql.Tx, entity, id string, fields map[string]any) error {
	definitions, err := scanRelationDefinitionsForEntity(ctx, tx, entity)
	if err != nil {
		return err
	}
	for _, definition := range definitions {
		value, present := fields[definition.Field]
		if !present || value == nil {
			continue
		}
		targetID, isString := value.(string)
		if !isString {
			continue
		}
		_, found, err := readRow(ctx, tx, definition.TargetEntity, targetID)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: %s/%s field %q references missing %s/%s", ErrRelationViolation, entity, id, definition.Field, definition.TargetEntity, targetID)
		}
	}
	return nil
}

func deleteProtectionError(entity, id string, references []RecordReference) error {
	shownReferences := references
	remainingCount := 0
	if len(shownReferences) > 5 {
		remainingCount = len(shownReferences) - 5
		shownReferences = shownReferences[:5]
	}
	parts := make([]string, 0, len(shownReferences))
	for _, reference := range shownReferences {
		parts = append(parts, reference.Entity+"/"+reference.ID+" field "+reference.Field)
	}
	message := fmt.Sprintf("%s/%s is referenced by %s", entity, id, strings.Join(parts, ", "))
	if remainingCount > 0 {
		message += fmt.Sprintf(" and %d more", remainingCount)
	}
	return fmt.Errorf("%w: %s", ErrDeleteProtected, message)
}
