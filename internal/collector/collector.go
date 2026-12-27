// Package collector sends a form a person filled in and submitted to the makers
// of Quantico Core. The program at the other end is in the folder collector/.
package collector

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// URL is the makers' collector. It emails each form to Contact.
const URL = "https://hello.quanticocrm.com"

// Contact is where to write to the makers directly.
const Contact = "hi@quanticocrm.com"

// Address turns an operator's setting into where a form goes: builtIn when it
// is not set, another place when it is a web address, and "", which is off, for
// anything else, empty included.
func Address(setting string, set bool, builtIn string) string {
	if !set {
		return builtIn
	}
	setting = strings.TrimSpace(setting)
	if strings.HasPrefix(setting, "https://") || strings.HasPrefix(setting, "http://") {
		return setting
	}
	return ""
}

var client = &http.Client{Timeout: 15 * time.Second,
	// Being sent on to another page is not an answer that the form was taken.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Post sends fields, and nothing else, as a web form would. The other end
// answers with a 2xx status only when it took them.
func Post(ctx context.Context, address string, fields url.Values) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(fields.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return do(request)
}

// Ready asks whether the other end could take a form now, and sends nothing
// about anyone.
func Ready(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	return do(request)
}

func do(request *http.Request) error {
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("it answered %s", response.Status)
	}
	return nil
}
