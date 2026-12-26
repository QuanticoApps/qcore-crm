package records

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
)

// ErrRecordIDCollisionBudgetExhausted means five minted ids collided, which
// effectively never happens; it exists so the retry loop is honest.
var ErrRecordIDCollisionBudgetExhausted = errors.New("record id collision budget exhausted")

// idAlphabet is lowercase alphanumeric, chosen per the product decision that
// customer-facing ids read like cont4xk9mq2w.
const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// mintRecordID builds prefixxxxxxxxx: the first four letters of the entity
// name lowercased (padded with x when shorter), plus eight random lowercase
// alphanumeric characters.
func mintRecordID(entity string) (string, error) {
	prefix := strings.ToLower(entity)
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	for len(prefix) < 4 {
		prefix += "x"
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var suffix strings.Builder
	for _, b := range buf {
		suffix.WriteByte(idAlphabet[int(b)%len(idAlphabet)])
	}
	return prefix + suffix.String(), nil
}

// CreateRecord mints a fresh id and writes the record. Retries on the
// vanishingly rare id collision so callers never see one.
func (s *Service) CreateRecord(ctx context.Context, entity string, fields map[string]any, source string) (Record, error) {
	for attempts := 0; attempts < 5; attempts++ {
		id, err := mintRecordID(entity)
		if err != nil {
			return Record{}, err
		}
		var out Record
		collision := false
		err = s.store.Update(ctx, func(tx *sql.Tx) error {
			_, found, err := readRow(ctx, tx, entity, id)
			if err != nil {
				return err
			}
			if found {
				collision = true
				return nil
			}
			out, err = s.putRecordInTransaction(ctx, tx, entity, id, fields, source)
			return err
		})
		if err != nil {
			return Record{}, err
		}
		if !collision {
			return out, nil
		}
	}
	return Record{}, ErrRecordIDCollisionBudgetExhausted
}
