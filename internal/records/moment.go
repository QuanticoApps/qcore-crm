package records

import (
	"database/sql/driver"
	"sync"
	"time"
	_ "time/tzdata" // the zones' rules, wherever the program runs

	"modernc.org/sqlite"
)

// A datetime field holds a moment, as RFC 3339 with its zone, or a day alone
// ("2026-12-31") when no time was given. A day alone has no zone: it is the
// same day everywhere. Which moments fall on a day depends on a zone, named as
// in "America/New_York"; the empty name is UTC.

// IsDay reports whether the text is a day alone.
func IsDay(text string) bool {
	_, err := time.Parse(time.DateOnly, text)
	return err == nil
}

// ValidDatetime reports whether a datetime field may hold the text.
func ValidDatetime(text string) bool {
	_, err := time.Parse(time.RFC3339, text)
	return err == nil || IsDay(text)
}

var zones sync.Map // name to *time.Location: reading one's rules is slow

// Zone finds a time zone by its name. "Local" is refused, as it says nothing
// about the caller's zone.
func Zone(name string) (*time.Location, bool) {
	if zone, ok := zones.Load(name); ok {
		return zone.(*time.Location), true
	}
	zone, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, false
	}
	zones.Store(name, zone)
	return zone, true
}

// zoneOr is Zone, with UTC for a name that is not known.
func zoneOr(name string) *time.Location {
	if zone, ok := Zone(name); ok {
		return zone
	}
	return time.UTC
}

// SameDatetime reports whether a stored datetime is the one asked for. A day
// alone stands for every moment of that day in the zone.
func SameDatetime(stored, asked, zone string) bool {
	if IsDay(asked) {
		return dayOf(stored, zone) == asked
	}
	return !IsDay(stored) && momentOf(stored, zone) == momentOf(asked, zone)
}

// dayOf is the day a datetime falls on in the zone.
func dayOf(text, zone string) string {
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return text
	}
	return at.In(zoneOr(zone)).Format(time.DateOnly)
}

// momentOf puts datetimes in an order text can be compared by. A day alone
// comes just before the first moment of that day.
func momentOf(text, zone string) string {
	const utc = "2006-01-02T15:04:05.000000000"
	if day, err := time.ParseInLocation(time.DateOnly, text, zoneOr(zone)); err == nil {
		return day.UTC().Format(utc)
	}
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return text
	}
	return at.UTC().Format(utc) + "Z"
}

// The same two for queries: qcore_day(value, zone) and qcore_moment(value, zone).
func init() {
	for name, of := range map[string]func(text, zone string) string{"qcore_day": dayOf, "qcore_moment": momentOf} {
		sqlite.MustRegisterDeterministicScalarFunction(name, 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			text, isText := args[0].(string)
			zone, _ := args[1].(string)
			if !isText {
				return args[0], nil
			}
			return of(text, zone), nil
		})
	}
}
