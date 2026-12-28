package objects

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/platform"
)

// standardObject is one of the built-in objects. Fields are
// "name:Label:type[:extra]"; "!" after the type marks it required and "~"
// read-only, kept by the CRM itself. extra is a lookup target or |-separated
// options, the default being the one marked "*", else the first; options that
// start with "|" have no default.
type standardObject struct {
	name, label, plural, display string
	search                       []string
	fields                       []string
}

func address(prefix, label string) []string {
	var out []string
	for _, part := range []string{"street:Street", "city:City", "state:State", "country:Country", "postal_code:Postal Code"} {
		name, title, _ := strings.Cut(part, ":")
		out = append(out, prefix+name+":"+label+title+":varchar")
	}
	return out
}

func standardObjects() []standardObject {
	join := func(parts ...[]string) (out []string) {
		for _, part := range parts {
			out = append(out, part...)
		}
		return out
	}
	return []standardObject{
		{
			name: "contacts", label: "Contact", plural: "Contacts", display: "first_name,last_name",
			search: []string{"first_name", "last_name", "email"},
			// name is "first last", kept by a record hook for lookups.
			fields: join([]string{"salutation_name:Salutation:enum:|Mr.|Ms.|Mrs.|Mx.|Dr.|Prof.", "first_name:First Name:varchar", "last_name:Last Name:varchar!",
				"name:Full Name:varchar", "title:Title:varchar", "email:Email:email", "phone:Phone:phone",
				"do_not_call:Do Not Call:bool", "do_not_email:Do Not Email:bool",
				"account_id:Account:link:accounts", "description:Description:text"}, address("address_", "")),
		},
		{
			name: "accounts", label: "Account", plural: "Accounts", display: "name",
			search: []string{"name", "email", "website"},
			fields: join([]string{"name:Name:varchar!", "domain:Domain:varchar", "website:Website:url", "email:Email:email",
				"phone:Phone:phone", "type:Type:enum:|Customer|Prospect|Partner|Vendor|Other",
				"industry:Industry:enum:|Accounting|Construction|Design|Education|Finance|Food and Drink|Healthcare|Legal|Logistics" +
					"|Manufacturing|Marketing|Nonprofit|Real Estate|Retail|Technology|Wholesale|Other",
				"parent_id:Parent Account:link:accounts", "description:Description:text"},
				address("billing_address_", "Billing "), address("shipping_address_", "Shipping ")),
		},
		{
			// Follow-ups, and every email the sync brings in. A record hook stamps completed_at.
			name: "tasks", label: "Task", plural: "Tasks", display: "name", search: []string{"name", mail.From, mail.To},
			fields: []string{"name:Subject:varchar!", "type:Type:enum:" + TypeEmail + "|" + TypeEvent + "|*" + TypeTask,
				mail.From + ":From:varchar~", mail.To + ":To:text~",
				"status:Status:enum:" + StatusOpen + "|" + StatusCompleted, "due_date:Due Date:datetime", "completed_at:Completed:datetime~",
				"account_id:Account:link:accounts", "contact_id:Contact:link:contacts", "description:Description:text"},
		},
	}
}

// What a task is, and where it stands. Every task has one of each, unless its
// owner added choices.
const (
	TypeEmail, TypeEvent, TypeTask = mail.Type, "Event", "Task"
	StatusOpen, StatusCompleted    = "Open", "Completed"
)

func (s standardObject) definitions() []Field {
	out := []Field{}
	for i, spec := range s.fields {
		parts := strings.Split(spec, ":")
		f := systemField(s.name, parts[0], parts[1], strings.TrimRight(parts[2], "!~"), i+1)
		f.IsReadOnly, f.IsRequired = strings.HasSuffix(parts[2], "~"), strings.HasSuffix(parts[2], "!")
		switch {
		case len(parts) > 3 && f.Type == "enum":
			f.Options = strings.Split(parts[3], "|")
			f.DefaultValue = flexString(f.Options[0])
			if f.Options[0] == "" {
				f.Options = f.Options[1:]
			}
			for i, option := range f.Options {
				if name, marked := strings.CutPrefix(option, "*"); marked {
					f.Options[i], f.DefaultValue = name, flexString(name)
				}
			}
		case len(parts) > 3:
			f.LinkEntity = parts[3]
		}
		out = append(out, f)
	}
	return append(out, systemField(s.name, "created_at", "Created At", "datetime", 98),
		systemField(s.name, "updated_at", "Modified At", "datetime", 99))
}

// install adds the standard objects. It only adds what is missing, so it is
// safe to repeat and never overwrites customizations. The one change it makes
// to a field it finds is to give a built-in field the type it has since got: a
// text field that became a choice list, keeping every value the records hold as
// a choice, and a date that may now have a time, whose days stay as they are.
// Rows may also hold every choice a built-in list has since got.
func (m *module) install(ctx context.Context, t *platform.Tenant) error {
	m.writes.Lock()
	defer m.writes.Unlock()
	for _, standard := range standardObjects() {
		var existing []Field
		err := t.DB.View(ctx, func(tx *sql.Tx) (err error) {
			existing, err = loadFields(ctx, tx, standard.name)
			return err
		})
		if err != nil {
			return err
		}
		schema, err := currentSchema(ctx, t, standard.name)
		if err != nil {
			return err
		}
		have := map[string]Field{}
		for _, f := range existing {
			have[f.Name] = f
		}
		var missing, typed []Field
		seen := map[string][]string{}
		for _, f := range standard.definitions() {
			old, found := have[f.Name]
			converts := found && !old.IsCustom &&
				(f.Type == "enum" && textual(old.Type) || f.Type == "datetime" && old.Type == "date")
			if found && !converts {
				known := schema.Fields[f.Name]
				if !old.IsCustom && known.Type == "enum" && slices.ContainsFunc(f.Options, func(option string) bool { return !slices.Contains(known.Options, option) }) {
					typed = append(typed, f)
				}
				continue
			}
			if converts {
				// The label and the other settings stay as they were found.
				old.Type, old.Options = f.Type, f.Options
				f = old
			}
			missing = append(missing, f)
			// A field the schema already types keeps that type, and one whose
			// stored values would not fit stays untyped: either way the
			// records stay writable.
			if _, declared := schema.Fields[f.Name]; declared && !converts {
				continue
			}
			options, err := existingData(ctx, t, f)
			var refused *platform.Error
			if errors.As(err, &refused) && refused.Status == 409 {
				if converts {
					missing = missing[:len(missing)-1] // it stays as it was
				}
				continue
			}
			if err != nil {
				return err
			}
			if converts {
				for _, option := range options {
					if option != "" && !slices.Contains(f.Options, option) {
						f.Options = append(f.Options, option)
					}
				}
				missing[len(missing)-1] = f
			}
			seen[f.Name] = options
			typed = append(typed, f)
		}
		if err := register(ctx, t, standard.name, typed, seen); err != nil {
			return err
		}
		err = t.DB.Update(ctx, func(tx *sql.Tx) error {
			_, found, err := loadObject(ctx, tx, standard.name)
			if err != nil {
				return err
			}
			if !found {
				object := newObject(objectInput{Name: standard.name, Label: standard.label, LabelPlural: standard.plural}, false)
				object.DisplayField, object.SearchFields = standard.display, standard.search
				if err := saveObject(ctx, tx, object); err != nil {
					return err
				}
			}
			for _, f := range missing {
				if err := saveField(ctx, tx, f); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
