package recordops

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// sampleAccounts are the rows an empty CRM starts with: three of each type. Every
// address ends in the reserved ".example", so real mail can never match one.
var sampleAccounts = []struct{ name, kind, industry, site, phone, city, country string }{
	{"Northwind Traders", "Customer", "Wholesale", "northwind.example", "+1 206 555 0101", "Seattle", "United States"},
	{"Harbor Lane Bakery", "Customer", "Food and Drink", "harborlane.example", "+1 617 555 0102", "Boston", "United States"},
	{"Brightside Dental", "Customer", "Healthcare", "brightside.example", "+1 512 555 0103", "Austin", "United States"},
	{"Cedar Ridge Outfitters", "Prospect", "Retail", "cedarridge.example", "+1 303 555 0104", "Denver", "United States"},
	{"Lumen Studio", "Prospect", "Design", "lumenstudio.example", "+44 20 7946 0105", "London", "United Kingdom"},
	{"Pioneer Freight", "Prospect", "Logistics", "pioneerfreight.example", "+1 312 555 0106", "Chicago", "United States"},
	{"Atlas Accounting", "Partner", "Accounting", "atlasaccounting.example", "+1 416 555 0107", "Toronto", "Canada"},
	{"Greenfield Web Agency", "Partner", "Marketing", "greenfield.example", "+61 2 5550 0108", "Sydney", "Australia"},
	{"Summit Legal", "Partner", "Legal", "summitlegal.example", "+1 415 555 0109", "San Francisco", "United States"},
}

// sampleContacts name their account by its place in sampleAccounts.
var sampleContacts = []struct {
	first, last, title, phone string
	account                   int
}{
	{"Maya", "Chen", "Purchasing Manager", "+1 206 555 0111", 0},
	{"Daniel", "Okafor", "Owner", "+1 617 555 0112", 1},
	{"Priya", "Raman", "Operations Lead", "+1 303 555 0114", 3},
	{"Tom", "Becker", "Creative Director", "+44 20 7946 0115", 4},
	{"Elena", "Rossi", "Partner", "+1 416 555 0117", 6},
	{"Sam", "Whitaker", "Account Director", "+61 2 5550 0118", 7},
}

// sampleTasks name their account by its place in sampleAccounts and their
// contact by its place in sampleContacts (-1 for none); due counts days from today.
var sampleTasks = []struct {
	subject, kind, status string
	due, account, contact int
}{
	{"Send the spring price list", "Task", "Open", 2, 0, 0},
	{"Call about the catering order", "Task", "Open", 1, 1, 1},
	{"Product demo", "Event", "Open", 5, 3, 2},
	{"Follow up on the proposal", "Task", "Open", 7, 5, -1},
	{"Sign the referral agreement", "Task", "Completed", -3, 6, 4},
}

// offerSamples gives a CRM its sample rows the first time it is set up, and
// only if it holds no rows yet. The offer is remembered, so rows the owner
// deletes never come back. A refusal is logged, not passed on: the screens
// must still open.
func offerSamples(ctx context.Context, t *platform.Tenant) error {
	first := false
	err := t.DB.Update(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO m_recordops_samples (id) VALUES (1)`)
		if err != nil {
			return err
		}
		offered, err := result.RowsAffected()
		first = offered > 0
		return err
	})
	if err != nil || !first {
		return err
	}
	tabs := map[string]object{}
	for _, p := range standardPacks {
		schema, _, err := t.Records.GetEntitySchema(ctx, p.entity)
		if err != nil {
			return err
		}
		rows, err := t.Records.ScanRecords(ctx, p.entity, "", 1)
		if err != nil || len(rows) > 0 {
			return err
		}
		tabs[p.entity] = object{name: p.entity, schema: schema}
	}
	if err := writeSamples(records.WithActor(ctx, "sample data"), t, tabs); err != nil {
		log.Printf("sample rows for %s: %v", t.ID, err)
	}
	return nil
}

// writeSamples writes every sample row or none.
func writeSamples(ctx context.Context, t *platform.Tenant, tabs map[string]object) error {
	return t.DB.Update(ctx, func(tx *sql.Tx) error {
		add := func(tab string, fields map[string]any) (string, error) {
			id := newID(tab)
			fields["description"] = "Sample row. Edit it or delete it."
			_, _, err := apply(ctx, tx, t, tabs[tab], id, fields, true)
			return id, err
		}
		accounts, contacts := make([]string, len(sampleAccounts)), make([]string, len(sampleContacts))
		var err error
		for i, a := range sampleAccounts {
			accounts[i], err = add("accounts", map[string]any{
				"name": a.name, "type": a.kind, "industry": a.industry, "domain": a.site, "website": "https://" + a.site,
				"email": "office@" + a.site, "phone": a.phone, "billing_address_city": a.city, "billing_address_country": a.country,
			})
			if err != nil {
				return err
			}
		}
		for i, c := range sampleContacts {
			contacts[i], err = add("contacts", map[string]any{
				"first_name": c.first, "last_name": c.last, "title": c.title, "phone": c.phone,
				"email": strings.ToLower(c.first) + "@" + sampleAccounts[c.account].site, "account_id": accounts[c.account],
			})
			if err != nil {
				return err
			}
		}
		for _, task := range sampleTasks {
			fields := map[string]any{"name": task.subject, "type": task.kind, "status": task.status, "account_id": accounts[task.account],
				"due_date": time.Now().AddDate(0, 0, task.due).Format(time.DateOnly)}
			if task.contact >= 0 {
				fields["contact_id"] = contacts[task.contact]
			}
			if _, err := add("tasks", fields); err != nil {
				return err
			}
		}
		return nil
	})
}
