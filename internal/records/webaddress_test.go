package records

import "testing"

func TestWebAddress(t *testing.T) {
	stored := map[string]string{
		"acme.com":                 "https://acme.com",
		"www.acme.com":             "https://www.acme.com",
		" acme.com/about?x=1 ":     "https://acme.com/about?x=1",
		"acme.com:8080/path":       "https://acme.com:8080/path",
		"//acme.com":               "https://acme.com",
		"localhost:3000":           "https://localhost:3000",
		"http://acme.com":          "http://acme.com",
		"https://acme.com":         "https://acme.com",
		"HTTPS://Acme.com":         "HTTPS://Acme.com",
		"https://acme.com/a%20b#c": "https://acme.com/a%20b#c",
	}
	for typed, want := range stored {
		if got, ok := WebAddress(typed); !ok || got != want {
			t.Errorf("%q: got %q %v, want %q", typed, got, ok, want)
		}
	}
	for _, typed := range []string{"", "  ", "javascript:alert(1)", "JavaScript:alert(1)", "javascript://acme.com/%0aalert(1)",
		"data:text/html,hi", "mailto:a@acme.com", "ftp://acme.com", "file:///etc/passwd", "hello", "hello world",
		"not an address", "https://", "http://acme", "acme.", ".com", "https://user:pw@acme.com", "acme.com/<script>"} {
		if got, ok := WebAddress(typed); ok {
			t.Errorf("%q was accepted as %q", typed, got)
		}
	}
}
