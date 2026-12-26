package gsync

import (
	"encoding/base64"
	"html"
	"io"
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/htmlindex"
)

// A message is a stranger's input: it is read up to maxTextInput bytes and
// stored cut at maxBody runes. Go's regexps cannot backtrack.
const (
	maxTextInput = 256 << 10
	maxBody      = 50_000
	maxSnippet   = 200
)

var headerWords = &mime.WordDecoder{CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
	encoding, err := htmlindex.Get(charset)
	if err != nil {
		return nil, err
	}
	return encoding.NewDecoder().Reader(input), nil
}}

func decodeHeader(value string) string {
	decoded, err := headerWords.DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

// decodeBody reads Gmail's base64url part data in the part's charset; data
// that does not decode reads as empty.
func decodeBody(data, charset string) string {
	data = data[:min(len(data), 4*maxTextInput/3+4)]
	data = strings.TrimRight(data, "=")
	if len(data)%4 == 1 { // a cut can leave a lone character
		data = data[:len(data)-1]
	}
	raw, err := base64.RawURLEncoding.DecodeString(data)
	if err != nil {
		return ""
	}
	if encoding, err := htmlindex.Get(charset); err == nil {
		if decoded, err := encoding.NewDecoder().Bytes(raw); err == nil {
			raw = decoded
		}
	}
	return strings.ReplaceAll(strings.ToValidUTF8(string(raw), "\uFFFD"), "\x00", "")
}

var (
	hiddenBlocks = regexp.MustCompile(`(?is)<style\b.*?(</style\s*>|$)|<script\b.*?(</script\s*>|$)`)
	lineBreaks   = regexp.MustCompile(`(?i)<br\b[^>]*>|</(p|div|tr|li|h[1-6])\s*>`)
	tags         = regexp.MustCompile(`<[a-zA-Z/!][^>]*>`)
	blankRuns    = regexp.MustCompile(`\n{3,}`)
	quoteMarkers = regexp.MustCompile(`(?i)^\s*(On .+ wrote:\s*|-{2,}\s*Original Message\s*-{2,}\s*|_{5,}\s*|From:\s.+|Begin forwarded message:\s*|-{3,}\s*Forwarded message\s*-{3,}\s*)$`)
)

func stripHTML(input string) string {
	input = hiddenBlocks.ReplaceAllString(input, "")
	input = lineBreaks.ReplaceAllString(input, "\n")
	return html.UnescapeString(tags.ReplaceAllString(input, ""))
}

// messageBody is the text without the history it quotes, cut at maxBody.
func messageBody(text string) string {
	text = text[:min(len(text), maxTextInput)]
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if quoteMarkers.MatchString(line) {
			lines = lines[:i]
			break
		}
	}
	for len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), ">") {
		lines = lines[:len(lines)-1]
	}
	body := strings.TrimSpace(blankRuns.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	return cut(body, maxBody)
}

func cut(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}

func snippetOf(body string) string {
	return cut(strings.Join(strings.Fields(body), " "), maxSnippet)
}

// person is one address on a message; email is lowercased.
type person struct {
	email, written, name string
}

// parsePeople reads an address header, skipping entries that are not addresses.
func parsePeople(header string) []person {
	if strings.TrimSpace(header) == "" {
		return nil
	}
	parser := &mail.AddressParser{WordDecoder: headerWords}
	list, err := parser.ParseList(header)
	if err != nil {
		for _, part := range strings.Split(header, ",") {
			if one, err := parser.Parse(part); err == nil {
				list = append(list, one)
			}
		}
	}
	var out []person
	seen := map[string]bool{}
	for _, address := range list {
		p := newPerson(address.Address, address.Name)
		if p.email != "" && !seen[p.email] {
			seen[p.email] = true
			out = append(out, p)
		}
	}
	return out
}

func newPerson(address, name string) person {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "@") {
		return person{}
	}
	return person{email: strings.ToLower(address), written: address, name: strings.TrimSpace(name)}
}

var messageID = regexp.MustCompile(`<[^<>]+>|[^\s<>]+`)

func normalizeMessageID(value string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(value), "<>"))
}

// threadRoot keys a conversation by its first message: References, then
// In-Reply-To, then the message's own id.
func threadRoot(references, inReplyTo, own string) string {
	for _, header := range []string{references, inReplyTo, own} {
		if found := messageID.FindString(header); found != "" {
			return normalizeMessageID(found)
		}
	}
	return ""
}
