// Package export downloads everything a CRM holds as one JSON file: each
// object with its fields, rules and rows, then the emails filed on them.
// Nothing secret is in the file: no passwords, keys, sign-ins, Gmail connection or Railway key.
package export

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/modules/rules"
	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// Format names the file's layout, so a reader can tell if it ever changes.
const Format = "crm-export/1"

var clock = time.Now

// Register adds the module to the app.
func Register(app *platform.App) {
	// A program sends its key or session in the usual header.
	app.Handle("GET", "/export", platform.SignedIn, download)
	// A browser can only save a large file straight to disk from a form, and a
	// form cannot set that header, so the session travels in the form instead.
	app.Handle("POST", "/export", platform.Public, func(r *platform.Request) (any, error) {
		if _, err := app.Authorize(r.Context(), r.Tenant, r.PostFormValue("access_token"), platform.SignedIn); err != nil {
			return nil, err
		}
		return download(r)
	})
}

type object struct {
	objects.Object
	fields []objects.Field
	rules  []rules.Rule
}

// download reads the definitions first, so a failure there is a plain error,
// and then streams the rows.
func download(r *platform.Request) (any, error) {
	ctx, t := r.Context(), r.Tenant
	var all []object
	err := t.DB.View(ctx, func(tx *sql.Tx) error {
		list, err := objects.All(ctx, tx)
		if err != nil {
			return err
		}
		for _, o := range list {
			fields, _, err := objects.Fields(ctx, tx, o.Name)
			if err != nil {
				return err
			}
			own, err := rules.All(ctx, tx, o.Name)
			if err != nil {
				return err
			}
			all = append(all, object{o, fields, own})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	now := clock().UTC()
	return platform.Stream{
		ContentType: "application/json",
		Header: http.Header{"Content-Disposition": {`attachment; filename="` + t.ID + "-export-" + now.Format("2006-01-02") + `.json"`},
			"Cache-Control": {"no-store"}},
		Write: func(w io.Writer) error { return write(ctx, w, t, all, now) },
	}, nil
}

// write sends the file a row at a time. A file cut short is not valid JSON,
// so a broken download cannot pass for a whole one.
func write(ctx context.Context, w io.Writer, t *platform.Tenant, all []object, now time.Time) error {
	out := &writer{w: w}
	out.text(`{"format":`).value(Format).text(`,"crm":`).value(t.ID).text(`,"exported_at":`).value(now.Format(time.RFC3339))
	out.text(`,"left_out":`).value("passwords, keys, sign-ins, the Gmail connection, the Railway key, and tabs that were deleted")
	out.text(`,"objects":[`)
	for i, o := range all {
		if i > 0 {
			out.text(",")
		}
		out.text(`{"name":`).value(o.Name).text(`,"label":`).value(o.Label).text(`,"label_plural":`).value(o.LabelPlural)
		out.text(`,"is_custom":`).value(o.IsCustom).text(`,"fields":`).value(o.fields).text(`,"rules":`).value(o.rules)
		out.text(`,"rows":`).rows(ctx, t, o.Name).text("}")
	}
	out.text(`],"emails":`).rows(ctx, t, "communications").text("}\n")
	return out.err
}

// writer keeps the first error, so the calls above read straight through.
type writer struct {
	w   io.Writer
	err error
}

func (o *writer) text(s string) *writer {
	if o.err == nil {
		_, o.err = io.WriteString(o.w, s)
	}
	return o
}

func (o *writer) value(v any) *writer {
	if o.err == nil {
		var data []byte
		if data, o.err = json.Marshal(v); o.err == nil {
			_, o.err = o.w.Write(data)
		}
	}
	return o
}

type row struct {
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

func (o *writer) rows(ctx context.Context, t *platform.Tenant, entity string) *writer {
	o.text("[")
	first := true
	if o.err == nil {
		o.err = t.Records.Each(ctx, entity, func(record records.Record) error {
			if !first {
				o.text(",")
			}
			first = false
			return o.text("\n").value(row{record.ID, record.Fields}).err
		})
	}
	return o.text("]")
}
