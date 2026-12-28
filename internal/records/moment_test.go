package records

import "testing"

func TestDatetimes(t *testing.T) {
	const eastern, pacific = "America/New_York", "America/Los_Angeles"
	for text, want := range map[string]bool{
		"2026-12-31": true, "2026-12-31T22:00:00Z": true, "2026-12-31T17:00:00-05:00": true,
		"2026-12-31T17:00:00": false, "2026-02-30": false, "soon": false, "": false,
	} {
		if ValidDatetime(text) != want {
			t.Errorf("ValidDatetime(%q) is not %v", text, want)
		}
	}
	for _, c := range []struct {
		stored, asked, zone string
		want                bool
	}{
		{"2026-12-31", "2026-12-31", eastern, true},
		{"2026-12-31", "2026-12-31", "Asia/Tokyo", true}, // a day alone never moves
		{"2027-01-01T03:00:00Z", "2026-12-31", eastern, true},
		{"2027-01-01T03:00:00Z", "2027-01-01", eastern, false},
		{"2027-01-01T03:00:00Z", "2027-01-01", "", true},
		{"2026-12-31T17:00:00-05:00", "2026-12-31T22:00:00Z", "", true}, // one moment, written two ways
		{"2026-12-31", "2026-12-31T05:00:00Z", eastern, false},          // no time was given
		{"", "2026-12-31", eastern, false},
	} {
		if SameDatetime(c.stored, c.asked, c.zone) != c.want {
			t.Errorf("SameDatetime(%q, %q, %q) is not %v", c.stored, c.asked, c.zone, c.want)
		}
	}
	// In order for the zone, on both sides of the spring clock change.
	for zone, order := range map[string][]string{
		eastern: {"2027-03-14", "2027-03-14T05:00:00Z", "2027-03-15T03:59:00Z", "2027-03-15", "2027-03-15T04:00:00Z"},
		pacific: {"2027-03-14T05:00:00Z", "2027-03-14", "2027-03-15T03:59:00Z", "2027-03-15T04:00:00Z", "2027-03-15"},
	} {
		for i := 1; i < len(order); i++ {
			if momentOf(order[i-1], zone) >= momentOf(order[i], zone) {
				t.Errorf("%s: %s does not come before %s", zone, order[i-1], order[i])
			}
		}
	}
	if _, ok := Zone("Mars/Olympus"); ok {
		t.Error("a zone that does not exist was found")
	}
}
