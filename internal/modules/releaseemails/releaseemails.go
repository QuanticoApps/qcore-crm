// Package releaseemails asks each signed-in person, every few sign-ins, for an
// email address to send news of new releases to, and passes it to the list the
// makers of Quantico Core keep. Nothing leaves the CRM until the person presses
// Sign up, and then only the address they typed.
package releaseemails

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
)

// The list. To keep it somewhere else, change these three together: the
// address the signup is posted to, as a web form; the form field that carries
// the email; and what the answer's page holds only when the signup was kept.
// Today it is a Jotform form, which emails each signup to Contact. Its own page
// is https://form.jotform.com/263595236037058.
const (
	listAddress = "https://submit.jotform.com/submit/263595236037058"
	listField   = "q2_q2_email0"
	listKept    = `class="thankyou`
)

// Contact is where a person writes to leave the list.
const Contact = "hi@quanticocrm.com"

const (
	// askEvery is how many sign-ins apart the pop-up shows: the 1st, 4th, 7th.
	askEvery = 3
	// triesAnHour keeps one person from flooding the list.
	triesAnHour = 5
)

// signins counts sign-ins on the form since the first; email is "" until the
// person signs up. signed_up_at is unix seconds.
const schema = `CREATE TABLE IF NOT EXISTS m_releaseemails_people (
	user_id TEXT PRIMARY KEY, signins INTEGER NOT NULL DEFAULT 0,
	email TEXT NOT NULL DEFAULT '', signed_up_at INTEGER NOT NULL DEFAULT 0)`

// Address turns the operator's setting into where signups go: the built-in
// list when it is empty, another list when it is a web address, and "", which
// is off, for anything else, so that "off", "no" and "false" all work.
func Address(setting string) string {
	setting = strings.TrimSpace(setting)
	switch {
	case setting == "":
		return listAddress
	case strings.HasPrefix(setting, "https://"), strings.HasPrefix(setting, "http://"):
		return setting
	}
	return ""
}

type service struct {
	app     *platform.App
	address string
	client  *http.Client
	limiter *platform.Limiter
}

// Module adds the calls behind the pop-up and the Account section. address
// comes from Address; with "" nothing is asked and nothing can be sent.
func Module(address string) platform.Module {
	return func(app *platform.App) {
		s := &service{app: app, address: address,
			client: &http.Client{Timeout: 15 * time.Second}, limiter: platform.NewLimiter(time.Hour)}
		app.GlobalTables(schema)
		app.Route("GET", "/v1/release-emails", platform.SignedIn, s.person(s.show))
		app.Route("POST", "/v1/release-emails", platform.SignedIn, s.person(s.signUp))
		app.Route("POST", "/v1/release-emails/signed-in", platform.SignedIn, s.person(s.signedIn))
	}
}

// person keeps keys out: a program or an AI assistant may not sign anyone up.
func (s *service) person(handler platform.Handler) platform.Handler {
	return func(r *platform.Request) (any, error) {
		if r.Principal.Key {
			return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
		}
		return handler(r)
	}
}

// view is what the screens read.
type view struct {
	On      bool   `json:"on"`      // the operator has not turned this off
	Ask     bool   `json:"ask"`     // show the pop-up now
	Email   string `json:"email"`   // the address signed up, or ""
	Suggest string `json:"suggest"` // the address the person signs in with
	Contact string `json:"contact"` // where to write to leave the list
}

func (s *service) view(r *platform.Request, email string) view {
	return view{On: s.address != "", Email: email, Suggest: r.Principal.Name, Contact: Contact}
}

func (s *service) read(r *platform.Request) (email string, err error) {
	err = s.app.Global().View(r.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(r.Context(), `SELECT email FROM m_releaseemails_people WHERE user_id = ?`, r.Principal.ID).Scan(&email)
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return email, err
}

func (s *service) show(r *platform.Request) (any, error) {
	email, err := s.read(r)
	return s.view(r, email), err
}

// signedIn is called by the screens once after each sign-in on the form. It
// counts the sign-in and says whether this is one to ask at.
func (s *service) signedIn(r *platform.Request) (any, error) {
	if s.address == "" {
		return s.view(r, ""), nil
	}
	var signins int
	var email string
	err := s.app.Global().Update(r.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(r.Context(), `INSERT INTO m_releaseemails_people (user_id, signins) VALUES (?, 1)
			ON CONFLICT (user_id) DO UPDATE SET signins = signins + 1 RETURNING signins, email`, r.Principal.ID).Scan(&signins, &email)
	})
	out := s.view(r, email)
	out.Ask = err == nil && email == "" && (signins-1)%askEvery == 0
	return out, err
}

func (s *service) signUp(r *platform.Request) (any, error) {
	if s.address == "" {
		return nil, platform.Forbidden("release emails are turned off on this CRM")
	}
	var in struct {
		Email string `json:"email"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	// Signing up again sends nothing.
	if already, err := s.read(r); err != nil || already != "" {
		return s.view(r, already), err
	}
	email, ok := signin.CleanEmail(in.Email)
	if !ok {
		return nil, platform.BadRequest("That is not an email address. Check it and try again.")
	}
	if ok, wait := s.limiter.Allow(r.Principal.ID, triesAnHour, time.Now()); !ok {
		return nil, r.TooMany(wait, "too many tries; try again later")
	}
	// Carried through even if the person closes the page, so that what was
	// sent is also remembered as sent.
	ctx := context.WithoutCancel(r.Context())
	if err := s.send(ctx, email); err != nil {
		log.Printf("releaseemails: a signup was not taken by the list: %v", err)
		return nil, platform.Errorf(http.StatusBadGateway, "Could not sign you up just now. Try again later, or write to %s.", Contact)
	}
	err := s.app.Global().Update(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO m_releaseemails_people (user_id, email, signed_up_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET email = excluded.email, signed_up_at = excluded.signed_up_at`,
			r.Principal.ID, email, time.Now().Unix())
		return err
	})
	return s.view(r, email), err
}

// send posts the address, and nothing else, to the list. Only a page that says
// the signup was kept counts: a form that is closed or full also answers.
func (s *service) send(ctx context.Context, email string) error {
	body := url.Values{listField: {email}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.address, strings.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	page, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(page), listKept) {
		return fmt.Errorf("it answered %s without saying the signup was kept", response.Status)
	}
	return nil
}
