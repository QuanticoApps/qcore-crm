package gsync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// mailbox answers like Gmail: changes since a place, a place it forgets, and
// a list by date, newest first and in pages.
type mailbox struct {
	f       *fixture
	arrived []arrival // oldest first
	forgot  int       // places before this one are no longer kept
	down    map[string]int
}

type arrival struct {
	id     string
	change int // the place in Gmail's history that added it
	at     time.Time
}

func newMailbox(f *fixture) *mailbox {
	m := &mailbox{f: f, down: map[string]int{}}
	f.google.set("/gmail/v1/users/me/profile", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"emailAddress": me, "historyId": strconv.Itoa(m.place())})
	}))
	f.google.set("/gmail/v1/users/me/history", http.HandlerFunc(m.history))
	f.google.set(messages, http.HandlerFunc(m.list))
	for page := 500; page <= 1500; page += 500 {
		f.google.set(fmt.Sprintf("%s?pageToken=%d", messages, page), http.HandlerFunc(m.list))
	}
	return m
}

func (m *mailbox) place() int {
	if len(m.arrived) == 0 {
		return 100
	}
	return m.arrived[len(m.arrived)-1].change
}

// arrive delivers n emails from Ada, each its own change, or all in one.
func (m *mailbox) arrive(n int, at time.Time, inOneChange bool) {
	change := m.place()
	for i := 0; i < n; i++ {
		if i == 0 || !inOneChange {
			change++
		}
		id := fmt.Sprintf("m%d", len(m.arrived)+1)
		body := gmailBody(id, "ada@lovelace.io", me, id, "hi")
		body["internalDate"] = strconv.FormatInt(at.UnixMilli(), 10)
		m.f.google.set(messages+"/"+id, body)
		m.arrived = append(m.arrived, arrival{id, change, at})
	}
}

func (m *mailbox) history(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.Atoi(r.URL.Query().Get("startHistoryId"))
	if since < m.forgot {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var changes []map[string]any
	last := 0
	for _, a := range m.arrived {
		if a.change <= since {
			continue
		}
		added := map[string]any{"message": map[string]any{"id": a.id}}
		if a.change == last {
			change := changes[len(changes)-1]
			change["messagesAdded"] = append(change["messagesAdded"].([]any), added)
			continue
		}
		last = a.change
		changes = append(changes, map[string]any{"id": strconv.Itoa(a.change), "messagesAdded": []any{added}})
	}
	answer := map[string]any{"historyId": strconv.Itoa(m.place())}
	if len(changes) > 500 {
		changes, answer["nextPageToken"] = changes[:500], "more"
	}
	answer["history"] = changes
	json.NewEncoder(w).Encode(answer)
}

func (m *mailbox) list(w http.ResponseWriter, r *http.Request) {
	if status := m.down["list"]; status != 0 {
		w.WriteHeader(status)
		return
	}
	since, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Query().Get("q"), "after:"), 10, 64)
	size, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
	from, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	var found []string
	for i := len(m.arrived) - 1; i >= 0; i-- {
		if m.arrived[i].at.Unix() > since {
			found = append(found, m.arrived[i].id)
		}
	}
	answer := map[string]any{}
	if found = found[min(from, len(found)):]; len(found) > size {
		found, answer["nextPageToken"] = found[:size], strconv.Itoa(from+size)
	}
	answer["messages"] = ids(found...)
	json.NewEncoder(w).Encode(answer)
}

// off makes the last complete check lie this far back, as after a long stop.
func (f *fixture) off(ago time.Duration) {
	f.t.Helper()
	at := time.Now().Add(-ago).Unix()
	_, err := f.syncer.state.db.Exec(`UPDATE sources SET last_synced_at = ?, caught_up_at = ?`, at, at)
	must(f.t, err)
}

func (f *fixture) filed(want int) {
	f.t.Helper()
	if got := len(f.all("communications")); got != want {
		f.t.Fatalf("filed %d emails, want %d", got, want)
	}
}

func TestShortStopCatchesUpOverSeveralChecks(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	m.arrive(620, time.Now(), false) // more than a check reads, and more than a page of history
	for i := 0; i < 6; i++ {
		f.sync()
	}
	f.filed(620)
	if gap := f.sync()[0].Sources[0].Gap; gap != nil {
		t.Fatalf("a short stop shows a gap: %+v", gap)
	}
}

func TestManyEmailsInOneChangeDoNotHoldTheSync(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	m.arrive(150, time.Now(), true)
	m.arrive(1, time.Now(), false)
	f.sync()
	f.sync()
	f.sync()
	f.filed(151)
}

func TestLongStopReadsWhatArrivedMeanwhile(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	day := 24 * time.Hour
	m.arrive(1, time.Now().Add(-60*day), false) // before the mailbox was connected
	f.connectAndStart()
	m.arrive(1, time.Now().Add(-30*day), false)
	f.sync()
	f.filed(1)

	f.off(30 * day)
	m.arrive(620, time.Now().Add(-10*day), false)
	m.forgot = m.place() // Google keeps none of the places before now
	if gap := f.sync()[0].Sources[0].Gap; gap == nil || gap.Found != 621 || gap.Left != 501 {
		t.Fatalf("gap = %+v", gap)
	}
	f.filed(120)                   // the one filed before the stop was read again, not filed again
	m.arrive(1, time.Now(), false) // while catching up
	for i := 0; i < 6; i++ {
		f.sync()
	}
	f.filed(622)
	if gap := f.sync()[0].Sources[0].Gap; gap.Found != 621 || gap.Left != 0 || time.Since(gap.Since) < 29*day {
		t.Fatalf("gap at the end = %+v", gap)
	}
}

func TestLongStopSurvivesRefusals(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	f.off(30 * 24 * time.Hour)
	m.arrive(200, time.Now().Add(-10*24*time.Hour), false)
	m.forgot = m.place()

	m.down["list"] = http.StatusTooManyRequests // Google will not list them now
	if got := f.sync()[0].Sources[0].LastError; got != "google asked to slow down" {
		t.Fatalf("last error = %q", got)
	}
	delete(m.down, "list")
	kept := f.google.answers[messages+"/m50"]
	f.google.set(messages+"/m50", http.StatusInternalServerError) // nor give this one
	f.sync()
	f.filed(49)
	f.google.set(messages+"/m50", kept)
	f.sync()
	f.sync()
	f.filed(200)
}

func TestSecondLongStopWhileCatchingUp(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	f.off(30 * 24 * time.Hour)
	m.arrive(300, time.Now().Add(-20*24*time.Hour), false) // a short stop's worth, only partly read
	f.sync()
	f.filed(120)
	m.arrive(10, time.Now().Add(-2*24*time.Hour), false)
	m.forgot = m.place()
	for i := 0; i < 4; i++ {
		f.sync()
	}
	f.filed(310)
}

func TestCatchingUpComesBackSooner(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	wait := func() time.Duration {
		var next int64
		must(t, f.syncer.state.db.QueryRow(`SELECT next_sync_at FROM sources`).Scan(&next))
		return time.Until(time.Unix(next, 0))
	}
	m.arrive(130, time.Now(), false)
	f.sync()
	if got := wait(); got > catchUpEvery {
		t.Fatalf("next check in %v while there is more to read", got)
	}
	f.sync()
	if got := wait(); got <= catchUpEvery {
		t.Fatalf("next check in %v with nothing left", got)
	}
}

func TestMailboxFromBeforeThisKeepsItsPlace(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	_, err := f.syncer.state.db.Exec(`UPDATE sources SET last_synced_at = ?`, time.Now().Add(-30*24*time.Hour).Unix())
	must(t, err)
	_, err = f.syncer.state.db.Exec(`ALTER TABLE sources DROP COLUMN caught_up_at; DROP TABLE missed; DROP TABLE gaps`)
	must(t, err)
	must(t, f.syncer.state.db.Close())
	f.syncer.state, err = openState(f.dataDir)
	must(t, err)
	m.arrive(5, time.Now().Add(-10*24*time.Hour), false)
	m.forgot = m.place()
	f.sync()
	f.filed(5)
}

func TestDisconnectForgetsMissedEmail(t *testing.T) {
	f := newFixture(t)
	f.contact("c1", "ada@lovelace.io")
	m := newMailbox(f)
	f.connectAndStart()
	f.off(30 * 24 * time.Hour)
	m.arrive(200, time.Now().Add(-10*24*time.Hour), false)
	m.forgot = m.place()
	f.sync()
	must(t, f.syncer.Disconnect(f.ctx, "acme", me))
	f.connectAndStart()
	if gap := f.sync()[0].Sources[0].Gap; gap != nil {
		t.Fatalf("a mailbox connected again kept its old gap: %+v", gap)
	}
	f.filed(120)
}
