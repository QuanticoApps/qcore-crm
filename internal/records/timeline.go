package records

import (
	"context"
	"database/sql"
	"strconv"
	"time"
)

// TimelineEntry is one event in a record's activity timeline: either a
// mutation of the record itself, or a mutation of another record whose
// fields reference it (link values, the contacts and account on an email).
type TimelineEntry struct {
	Seq     uint64    `json:"seq"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"` // "mutation" | "reference"
	Entity  string    `json:"entity"`
	ID      string    `json:"id"`
	Op      string    `json:"op"`
	Source  string    `json:"source"`
	Changed []string  `json:"changed,omitempty"`
}

// GetTimeline reads the write-time timeline index: mutation rows for the
// record itself plus reference rows for its id, joined back to the events
// table. Cost scales with the record's activity, not the log size.
func (s *Service) GetTimeline(ctx context.Context, entity, id string, limit int) ([]TimelineEntry, error) {
	entries := []TimelineEntry{}
	err := s.store.View(ctx, func(tx *sql.Tx) error {
		query := `SELECT DISTINCT seq, kind FROM timeline_refs
			WHERE (kind = 'mutation' AND entity = ? AND id = ?) OR (kind = 'reference' AND id = ?)
			ORDER BY seq`
		if limit > 0 {
			query += ` LIMIT ` + strconv.Itoa(limit)
		}
		rows, err := tx.QueryContext(ctx, query, entity, id, id)
		if err != nil {
			return err
		}
		type seqKind struct {
			seq  int64
			kind string
		}
		var seqs []seqKind
		for rows.Next() {
			var sk seqKind
			if err := rows.Scan(&sk.seq, &sk.kind); err != nil {
				rows.Close()
				return err
			}
			seqs = append(seqs, sk)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, sk := range seqs {
			eventRows, err := tx.QueryContext(ctx,
				`SELECT seq, at, op, entity, id, version, source, changed, fields FROM events WHERE seq = ?`, sk.seq)
			if err != nil {
				return err
			}
			for eventRows.Next() {
				event, err := scanEventRow(eventRows)
				if err != nil {
					eventRows.Close()
					return err
				}
				kind := sk.kind
				if event.Entity == entity && event.ID == id {
					kind = "mutation"
				} else {
					kind = "reference"
				}
				entries = append(entries, timelineEntryFromEvent(event, kind))
			}
			eventRows.Close()
			if err := eventRows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func timelineEntryFromEvent(event Event, kind string) TimelineEntry {
	return TimelineEntry{
		Seq:     event.Seq,
		At:      event.At,
		Kind:    kind,
		Entity:  event.Entity,
		ID:      event.ID,
		Op:      event.Op,
		Source:  event.Source,
		Changed: event.Changed,
	}
}
