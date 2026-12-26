package records

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// A leading "word:" is a scheme unless only a port number follows the name,
// as in acme.com:8080.
var (
	schemePattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):(.*)$`)
	portPattern   = regexp.MustCompile(`^[0-9]+(/|\?|#|$)`)
)

// WebAddress returns a web address as it is stored: one typed with no scheme,
// such as acme.com, gets https:// in front; http:// and https:// stay as
// typed. Anything else (javascript:, data:, words that are no address) is
// refused.
func WebAddress(typed string) (string, bool) {
	text := strings.TrimSpace(typed)
	if text == "" || strings.ContainsAny(text, " \t\r\n<>\"'`") {
		return "", false
	}
	scheme := ""
	if m := schemePattern.FindStringSubmatch(text); m != nil && !portPattern.MatchString(m[2]) {
		scheme = strings.ToLower(m[1])
	}
	switch scheme {
	case "":
		text = "https://" + strings.TrimLeft(text, "/")
	case "http", "https":
	default:
		return "", false
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.User != nil {
		return "", false
	}
	host := parsed.Hostname()
	if host == "" || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") ||
		!(strings.Contains(host, ".") || strings.Contains(host, ":") || strings.EqualFold(host, "localhost")) {
		return "", false
	}
	return text, true
}

// notWebAddress is the refusal a person reads when a web-address field holds
// something else.
func notWebAddress(field string, value any) error {
	return &Rejected{Status: 400, Details: []string{field},
		Message: fmt.Sprintf("%v is not a web address. Type one like acme.com or https://acme.com.", value)}
}
