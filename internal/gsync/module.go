package gsync

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// Module serves a tenant's Google mailboxes and checks them in the background.
// A tenant syncs once it has a Google app: the operator's, from the
// environment, or keys the tenant typed into the Gmail screen.
func Module(config Config) platform.Module {
	return func(app *platform.App) {
		// A server that cannot keep its mailboxes must not run.
		s, err := New(config, app.Manager)
		if err != nil {
			log.Fatalf("start google sync: %v", err)
		}
		s.open = func(ctx context.Context, id string) (*records.Service, error) {
			t, err := app.Tenant(ctx, id)
			if err != nil {
				return nil, err
			}
			// Email waits until what an earlier version stored is in today's form.
			return t.Records, t.Behind
		}
		app.Job("google-sync", time.Minute, func(ctx context.Context, t *platform.Tenant) error {
			return s.RunDue(ctx, t.ID)
		})
		if config.ClientID != "" {
			log.Printf("google sync enabled; redirect URI %s", s.redirectURI())
		}
		app.Once("emails as tasks", carryEmails)
		routes(app, s)
		unfiledRoutes(app, s)
	}
}

func routes(app *platform.App, s *Syncer) {
	// configured guards the routes that need a Google app.
	configured := func(handler platform.Handler) platform.Handler {
		return func(r *platform.Request) (any, error) {
			result, err := handler(r)
			switch {
			case errors.Is(err, ErrNoKeys):
				err = platform.Errorf(http.StatusServiceUnavailable, "%v", err)
			case errors.Is(err, ErrNotConnected) || errors.Is(err, errNotSkipped):
				err = platform.NotFound("%v", err)
			}
			return result, err
		}
	}
	list := func(connections []Connection, err error) (any, error) {
		return map[string]any{"configured": true, "connections": connections}, err
	}
	app.Handle("GET", "/google", platform.SignedIn, func(r *platform.Request) (any, error) {
		from, clientID, err := s.Keys(r.Context(), r.Tenant.ID)
		if err != nil {
			return nil, err
		}
		connections, err := s.Connections(r.Context(), r.Tenant.ID)
		// keys is "file", "screen", "relay" or "": where the Google app comes
		// from. relay names the sign-in relay this server may use, if any.
		return map[string]any{"configured": from != "", "connections": connections,
			"redirect_uri": s.redirectURI(), "keys": from, "client_id": clientID, "relay": s.RelayHost()}, err
	})
	// The keys are secrets: only a person signed in with a password sets them.
	app.Handle("PUT", "/google/keys", platform.SignedIn, func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		var keys struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		}
		if err := r.Decode(&keys); err != nil {
			return nil, err
		}
		err := s.SetKeys(r.Context(), r.Tenant.ID, keys.ClientID, keys.ClientSecret)
		if errors.Is(err, ErrBadKeys) {
			err = platform.BadRequest("%v", err)
		}
		return map[string]bool{"saved": true}, err
	})
	app.Handle("DELETE", "/google/keys", platform.SignedIn, func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		return map[string]bool{"deleted": true}, s.ForgetKeys(r.Context(), r.Tenant.ID)
	})
	app.Handle("GET", "/google/skipped", platform.SignedIn, func(r *platform.Request) (any, error) {
		skipped, err := s.Skipped(r.Context(), r.Tenant.ID)
		return map[string]any{"skipped": skipped}, err
	})
	app.Handle("POST", "/google/skipped/{email}/add", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		return map[string]bool{"added": true}, s.AddSkipped(r.Context(), r.Tenant.ID, r.PathValue("email"))
	}))
	app.Handle("DELETE", "/google/skipped/{email}", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		return map[string]bool{"deleted": true}, s.Dismiss(r.Context(), r.Tenant.ID, r.PathValue("email"))
	}))
	app.Handle("POST", "/google/connect", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		link, err := s.ConnectURL(r.Context(), r.Tenant.ID)
		return map[string]string{"url": link}, err
	}))
	app.Handle("POST", "/google/sync", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		return list(s.SyncNow(r.Context(), r.Tenant.ID))
	}))
	app.Handle("PATCH", "/google/{email}", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		var settings Settings
		if err := r.Decode(&settings); err != nil {
			return nil, err
		}
		return s.Configure(r.Context(), r.Tenant.ID, r.PathValue("email"), settings)
	}))
	app.Handle("POST", "/google/older/{email}", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		var ask struct {
			Days int `json:"days"` // 0 brings in all of it
		}
		if err := r.Decode(&ask); err != nil {
			return nil, err
		}
		connection, err := s.BringOlder(r.Context(), r.Tenant.ID, r.PathValue("email"), ask.Days)
		if errors.Is(err, ErrBadOlder) {
			err = platform.BadRequest("%v", err)
		}
		return connection, err
	}))
	app.Handle("DELETE", "/google/older/{email}", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		return s.StopOlder(r.Context(), r.Tenant.ID, r.PathValue("email"))
	}))
	app.Handle("DELETE", "/google/{email}", platform.SignedIn, configured(func(r *platform.Request) (any, error) {
		return map[string]bool{"deleted": true}, s.Disconnect(r.Context(), r.Tenant.ID, r.PathValue("email"))
	}))
	// Google's return has no bearer token: the one-time state authorises it.
	app.Route("GET", CallbackPath, platform.Public, configured(func(r *platform.Request) (any, error) {
		query := r.URL.Query()
		email, err := s.Finish(r.Context(), query.Get("state"), query.Get("code"))
		status, message := http.StatusOK, fmt.Sprintf("%s is connected.", email)
		switch {
		case errors.Is(err, ErrBadSignIn):
			status, message = http.StatusBadRequest, err.Error()
		case err != nil:
			status, message = http.StatusInternalServerError, "Connecting failed. Start again."
		}
		return platform.Raw{Status: status, ContentType: "text/html; charset=utf-8",
			Header: http.Header{"Referrer-Policy": {"no-referrer"}},
			Body:   []byte("<!doctype html><meta charset=utf-8><title>Gmail</title><link rel=icon href=/favicon.ico><p>" + html.EscapeString(message) + `</p><p><a href="/">Back to the CRM</a></p>`)}, nil
	}))
}
