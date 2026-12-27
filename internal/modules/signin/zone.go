package signin

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fastcrm/qcore/internal/platform"
)

// zoneSchema holds the time zone an account chose. No row means the default.
const zoneSchema = `CREATE TABLE IF NOT EXISTS m_signin_zone (
	user_id TEXT PRIMARY KEY, zone TEXT NOT NULL)`

type zoneChoice struct {
	Zone  string `json:"zone"`
	Label string `json:"label"`
}

// zoneChoices are the time zones an account may choose. The first is the
// default; the rest of North America follows, then the world from west to east.
// Only the screens use the zone, and the browser knows its rules: everything
// stored or sent stays in UTC.
var zoneChoices = []zoneChoice{
	{"America/New_York", "Eastern Time (New York)"},
	{"America/Chicago", "Central Time (Chicago)"},
	{"America/Denver", "Mountain Time (Denver)"},
	{"America/Phoenix", "Arizona (Phoenix)"},
	{"America/Los_Angeles", "Pacific Time (Los Angeles)"},
	{"America/Anchorage", "Alaska (Anchorage)"},
	{"Pacific/Honolulu", "Hawaii (Honolulu)"},
	{"America/Halifax", "Atlantic Time (Halifax)"},
	{"America/Puerto_Rico", "Puerto Rico (San Juan)"},
	{"America/St_Johns", "Newfoundland (St. John's)"},
	{"America/Mexico_City", "Mexico City"},
	{"America/Bogota", "Bogotá, Lima"},
	{"America/Santiago", "Santiago"},
	{"America/Sao_Paulo", "São Paulo"},
	{"America/Argentina/Buenos_Aires", "Buenos Aires"},
	{"Atlantic/Azores", "Azores"},
	{"UTC", "UTC"},
	{"Europe/London", "London"},
	{"Europe/Dublin", "Dublin"},
	{"Europe/Lisbon", "Lisbon"},
	{"Africa/Lagos", "Lagos"},
	{"Europe/Paris", "Paris, Berlin, Madrid, Rome"},
	{"Africa/Johannesburg", "Johannesburg"},
	{"Africa/Cairo", "Cairo"},
	{"Europe/Athens", "Athens, Helsinki"},
	{"Asia/Jerusalem", "Jerusalem"},
	{"Europe/Istanbul", "Istanbul"},
	{"Africa/Nairobi", "Nairobi"},
	{"Asia/Riyadh", "Riyadh"},
	{"Europe/Moscow", "Moscow"},
	{"Asia/Tehran", "Tehran"},
	{"Asia/Dubai", "Dubai"},
	{"Asia/Kabul", "Kabul"},
	{"Asia/Karachi", "Karachi"},
	{"Asia/Kolkata", "India (Mumbai, Delhi)"},
	{"Asia/Kathmandu", "Kathmandu"},
	{"Asia/Dhaka", "Dhaka"},
	{"Asia/Yangon", "Yangon"},
	{"Asia/Bangkok", "Bangkok, Hanoi"},
	{"Asia/Jakarta", "Jakarta"},
	{"Asia/Shanghai", "Beijing, Shanghai"},
	{"Asia/Hong_Kong", "Hong Kong"},
	{"Asia/Singapore", "Singapore"},
	{"Asia/Manila", "Manila"},
	{"Australia/Perth", "Perth"},
	{"Asia/Tokyo", "Tokyo"},
	{"Asia/Seoul", "Seoul"},
	{"Australia/Adelaide", "Adelaide"},
	{"Australia/Darwin", "Darwin"},
	{"Australia/Brisbane", "Brisbane"},
	{"Australia/Sydney", "Sydney, Melbourne"},
	{"Pacific/Auckland", "Auckland"},
}

func zoneFor(ctx context.Context, tx *sql.Tx, userID string) (string, error) {
	zone := zoneChoices[0].Zone
	err := tx.QueryRowContext(ctx, `SELECT zone FROM m_signin_zone WHERE user_id = ?`, userID).Scan(&zone)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return zone, err
}

func (s *service) timeZone(r *platform.Request) (any, error) {
	ctx := r.Context()
	var zone string
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		zone, err = zoneFor(ctx, tx, r.Principal.ID)
		return err
	})
	return map[string]any{"zone": zone, "choices": zoneChoices}, err
}

func (s *service) setTimeZone(r *platform.Request) (any, error) {
	var in struct {
		Zone string `json:"zone"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	allowed := false
	for _, c := range zoneChoices {
		allowed = allowed || c.Zone == in.Zone
	}
	if !allowed {
		return nil, platform.BadRequest("choose one of the time zones offered")
	}
	ctx := r.Context()
	err := s.update(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO m_signin_zone (user_id, zone) VALUES (?, ?)
			ON CONFLICT (user_id) DO UPDATE SET zone = excluded.zone`, r.Principal.ID, in.Zone)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.timeZone(r)
}
