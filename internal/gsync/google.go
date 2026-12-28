package gsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
)

const (
	sourceGmail = mail.Source

	scopeGmail = "https://www.googleapis.com/auth/gmail.readonly"

	maxAnswerBytes = 16 << 20
)

type endpoints struct{ auth, token, revoke, gmail string }

// googleEndpoints is Google's, or one stand-in host for tests and verify.sh.
func googleEndpoints(override string) endpoints {
	if override != "" {
		base := strings.TrimSuffix(override, "/")
		return endpoints{base + "/auth", base + "/token", base + "/revoke",
			base + "/gmail/v1/users/me"}
	}
	return endpoints{
		"https://accounts.google.com/o/oauth2/v2/auth",
		"https://oauth2.googleapis.com/token",
		"https://oauth2.googleapis.com/revoke",
		"https://gmail.googleapis.com/gmail/v1/users/me",
	}
}

type token struct {
	access, refresh string
	expiresAt       time.Time
	scope           string
}

// errReconnect means Google no longer honours the grant.
var errReconnect = errors.New("google access was withdrawn; connect the mailbox again")

// errCursorGone means Google forgot the bookmark, or the message asked for.
var errCursorGone = errors.New("google no longer keeps this sync position")

type rateLimited struct{ retryAfter time.Duration }

func (r rateLimited) Error() string { return "google asked to slow down" }

type statusError struct {
	status int
	reason string
}

func (e statusError) Error() string { return fmt.Sprintf("google answered %d: %s", e.status, e.reason) }

func (s *Syncer) requestToken(ctx context.Context, app googleApp, form url.Values) (token, error) {
	var err error
	verifier := form.Get("verifier")
	form.Del("verifier")
	var request *http.Request
	if app.relay != "" {
		// The relay holds the secret: it is sent only what it needs to ask Google.
		target, ask := app.relay+"/refresh", map[string]string{"refresh_token": form.Get("refresh_token")}
		if form.Get("grant_type") == "authorization_code" {
			target, ask = app.relay+"/token", map[string]string{"code": form.Get("code"), "verifier": verifier}
		}
		encoded, err := json.Marshal(ask)
		if err != nil {
			return token{}, err
		}
		if request, err = http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded)); err != nil {
			return token{}, err
		}
		request.Header.Set("Content-Type", "application/json")
	} else {
		form.Set("client_id", app.id)
		form.Set("client_secret", app.secret)
		if request, err = http.NewRequestWithContext(ctx, http.MethodPost, s.urls.token, strings.NewReader(form.Encode())); err != nil {
			return token{}, err
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := s.client.Do(request)
	if err != nil {
		if app.relay != "" {
			// The cause can quote the address asked; the relay's is enough.
			return token{}, errors.New("the sign-in relay could not be reached; it is tried again at the next check")
		}
		return token{}, fmt.Errorf("reach google sign-in: %w", err)
	}
	defer response.Body.Close()
	var body struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
		Error        string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswerBytes)).Decode(&body); err != nil {
		return token{}, fmt.Errorf("read google sign-in answer (%d): %w", response.StatusCode, err)
	}
	if body.Error == "invalid_grant" {
		return token{}, errReconnect
	}
	if response.StatusCode != http.StatusOK || body.AccessToken == "" {
		return token{}, statusError{response.StatusCode, body.Error}
	}
	return token{
		access:    body.AccessToken,
		refresh:   body.RefreshToken,
		expiresAt: time.Now().Add(time.Duration(body.ExpiresIn) * time.Second),
		scope:     body.Scope,
	}, nil
}

// accessToken returns a live access token, refreshing and saving it if due.
// A mailbox whose way of signing in is gone gets none, so its checks stop
// when the screen says so and not up to an hour later.
func (s *Syncer) accessToken(ctx context.Context, c *Connection) (string, error) {
	app, err := s.appOf(ctx, c)
	if err != nil {
		return "", err
	}
	if time.Until(c.expiresAt) > time.Minute {
		return c.accessToken, nil
	}
	fresh, err := s.requestToken(ctx, app, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.refreshToken}})
	if err != nil {
		return "", err
	}
	c.accessToken, c.expiresAt = fresh.access, fresh.expiresAt
	return c.accessToken, s.state.saveAccessToken(ctx, c.Tenant, c.Email, c.accessToken, c.expiresAt)
}

// get reads one Gmail resource into out.
func (s *Syncer) get(ctx context.Context, accessToken, target string, query url.Values, out any) error {
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	response, err := s.client.Do(request)
	if err != nil {
		return fmt.Errorf("reach google: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
	if err != nil {
		return fmt.Errorf("read google answer: %w", err)
	}
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("google answered in a shape qcore does not read: %w", err)
		}
		return nil
	}
	var failure struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &failure) // the status alone is enough without a message
	switch {
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone:
		return errCursorGone
	case response.StatusCode == http.StatusUnauthorized:
		return errReconnect
	case response.StatusCode == http.StatusTooManyRequests,
		response.StatusCode == http.StatusForbidden && rateReason.MatchString(failure.Error.Message):
		return rateLimited{backoff(response.Header.Get("Retry-After"))}
	}
	return statusError{response.StatusCode, failure.Error.Message}
}

var rateReason = regexp.MustCompile(`(?i)rate|quota|limit ?exceeded`)

func backoff(header string) time.Duration {
	wait := 30 * time.Second
	if seconds, err := strconv.Atoi(header); err == nil {
		wait = time.Duration(seconds) * time.Second
	}
	return min(max(wait, 30*time.Second), 15*time.Minute)
}
