// Package questions passes a question or a feature request that a signed-in
// person wrote under Account on to the makers of Quantico Core, who get it as
// an email they can reply to. The CRM keeps no copy.
package questions

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fastcrm/qcore/internal/collector"
	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
)

// URL is where a question goes when the operator has not said otherwise.
const URL = collector.URL + "/question"

const (
	sendsAnHour = 5
	maxMessage  = 4000 // characters
	maxVersion  = 100
)

type service struct {
	address string
	limiter *platform.Limiter
}

// Module adds the calls behind the Help section of the Account screen. address
// comes from collector.Address; with "" the section is gone and nothing can be sent.
func Module(address string) platform.Module {
	return func(app *platform.App) {
		s := &service{address: address, limiter: platform.NewLimiter(time.Hour)}
		app.Route("GET", "/v1/questions", platform.SignedIn, s.show)
		app.Route("POST", "/v1/questions", platform.SignedIn, s.send)
	}
}

// view is what the form starts with.
type view struct {
	On      bool   `json:"on"`      // the operator has not turned it off
	Suggest string `json:"suggest"` // the address the person signs in with
	Contact string `json:"contact"` // where to write instead
}

func (s *service) show(r *platform.Request) (any, error) {
	return view{On: s.address != "", Suggest: r.Principal.Name, Contact: collector.Contact}, nil
}

// send passes on what the form shows, and nothing else. The version comes from
// the screen, so that what the person was shown is what is sent.
func (s *service) send(r *platform.Request) (any, error) {
	if r.Principal.Key {
		return nil, platform.Forbidden("sign in with your password to do this; a key cannot")
	}
	if s.address == "" {
		return nil, platform.Forbidden("questions are turned off on this CRM")
	}
	var in struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Email   string `json:"email"`
		Version string `json:"version"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	message := strings.TrimSpace(in.Message)
	email, ok := signin.CleanEmail(in.Email)
	switch {
	case in.Kind != "question" && in.Kind != "feature":
		return nil, platform.BadRequest("kind must be question or feature")
	case message == "":
		return nil, platform.BadRequest("Write a message first.")
	case utf8.RuneCountInString(message) > maxMessage:
		return nil, platform.BadRequest("That message is too long. Keep it under 4,000 characters.")
	case !ok:
		return nil, platform.BadRequest("That is not an email address. Check it and try again.")
	case len(in.Version) > maxVersion:
		return nil, platform.BadRequest("version is too long")
	}
	if ok, wait := s.limiter.Allow(r.Principal.ID, sendsAnHour, time.Now()); !ok {
		return nil, r.TooMany(wait, "too many tries; try again later")
	}
	// Carried through even if the person closes the page.
	err := collector.Post(context.WithoutCancel(r.Context()), s.address, url.Values{
		"kind": {in.Kind}, "message": {message}, "email": {email}, "version": {in.Version}})
	if err != nil {
		log.Printf("questions: one was not taken: %v", err)
		return nil, platform.Errorf(http.StatusBadGateway, "Could not send it just now. Try again later, or write to %s.", collector.Contact)
	}
	return map[string]string{"email": email}, nil
}
