package gsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/mail"
	"github.com/fastcrm/qcore/internal/modules/objects"
)

// Gmail is forward-only: the first check records the mailbox's history id
// and imports nothing; later ones read what arrived since. When Google no
// longer keeps that place, the gap is filled by date (see missed.go).

const maxMessagesPerCheck = 120

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Filename string `json:"filename"`
	Headers  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	Body struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID           string    `json:"id"`
	LabelIDs     []string  `json:"labelIds"`
	InternalDate string    `json:"internalDate"`
	Payload      gmailPart `json:"payload"`
}

type gmailHistory struct {
	History []struct {
		ID            string `json:"id"`
		MessagesAdded []struct {
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
		} `json:"messagesAdded"`
	} `json:"history"`
	NextPageToken string `json:"nextPageToken"`
	HistoryID     string `json:"historyId"`
}

// syncGmail returns the cursor to keep, even when it also returns an error.
func (s *Syncer) syncGmail(ctx context.Context, job *job, cursor string) (string, error) {
	started := time.Now()
	if cursor == "" {
		place, err := s.gmailPlace(ctx, job)
		if err == nil {
			job.caughtUpTo = started
		}
		return place, err
	}
	fetched, err := s.fileMissed(ctx, job)
	if err != nil || job.more {
		return cursor, err
	}
	var history gmailHistory
	err = s.get(ctx, job.accessToken, s.urls.gmail+"/history", url.Values{
		"startHistoryId": {cursor}, "historyTypes": {"messageAdded"}, "maxResults": {"500"},
	}, &history)
	if errors.Is(err, errCursorGone) {
		return s.findMissed(ctx, job, cursor)
	}
	if err != nil {
		return cursor, err
	}

	var files filer
	seen := map[string]bool{}
	for _, entry := range history.History {
		// Between entries only: the place kept cannot point inside one.
		if fetched >= maxMessagesPerCheck {
			job.more = true
			return files.end(cursor)
		}
		for _, added := range entry.MessagesAdded {
			id := added.Message.ID
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			fetched++
			if err := s.fileGmail(ctx, job, &files, id, cursor); err != nil {
				return files.place(cursor), err
			}
		}
		if entry.ID != "" {
			cursor = entry.ID
		}
	}
	// A history longer than one page continues from its last record.
	if history.NextPageToken != "" {
		job.more = true
		return files.end(cursor)
	}
	job.caughtUpTo = started
	if history.HistoryID != "" {
		cursor = history.HistoryID
	}
	return files.end(cursor)
}

// gmailPlace is where the mailbox's history stands now.
func (s *Syncer) gmailPlace(ctx context.Context, job *job) (string, error) {
	var profile struct {
		HistoryID string `json:"historyId"`
	}
	err := s.get(ctx, job.accessToken, s.urls.gmail+"/profile", nil, &profile)
	return profile.HistoryID, err
}

// fileGmail reads one message and files it. Its error is Google's; a message
// that cannot be stored is the filer's to handle.
func (s *Syncer) fileGmail(ctx context.Context, job *job, files *filer, id, cursor string) error {
	var message gmailMessage
	err := s.get(ctx, job.accessToken, s.urls.gmail+"/messages/"+url.PathEscape(id), url.Values{"format": {"full"}}, &message)
	if errors.Is(err, errCursorGone) {
		return nil // deleted since it arrived
	}
	if err != nil {
		return err
	}
	if parsed, ok := parseGmail(message); ok {
		files.file(job, id, cursor, func() error { return s.storeMessage(ctx, job, parsed) })
	}
	return nil
}

func (p gmailPart) header(name string) string {
	for _, header := range p.Headers {
		if strings.EqualFold(header.Name, name) {
			return strings.TrimSpace(header.Value)
		}
	}
	return ""
}

func (p gmailPart) isAttachment() bool {
	return p.Filename != "" || strings.HasPrefix(strings.ToLower(p.header("content-disposition")), "attachment")
}

func (p gmailPart) find(mimeType string) (gmailPart, bool) {
	if p.MimeType == mimeType && p.Filename == "" && p.Body.Data != "" {
		return p, true
	}
	for _, child := range p.Parts {
		if child.isAttachment() {
			continue
		}
		if found, ok := child.find(mimeType); ok {
			return found, true
		}
	}
	return gmailPart{}, false
}

func (p gmailPart) text() string {
	charset := ""
	if _, after, found := strings.Cut(strings.ToLower(p.header("content-type")), "charset="); found {
		charset, _, _ = strings.Cut(strings.TrimPrefix(after, `"`), ";")
		charset = strings.Trim(charset, `" `)
	}
	return decodeBody(p.Body.Data, charset)
}

// plainText prefers the text/plain part, else the HTML read as text.
func (p gmailPart) plainText() string {
	if plain, ok := p.find("text/plain"); ok {
		return plain.text()
	}
	if rich, ok := p.find("text/html"); ok {
		return stripHTML(rich.text())
	}
	return ""
}

type message struct {
	rfcID, rootID, subject, body string
	from                         person
	to                           []person
	sentAt                       time.Time
	bulk                         bool // a newsletter or mailing list
}

// parseGmail is false for drafts, spam, trash and messages missing what
// filing needs.
func parseGmail(raw gmailMessage) (message, bool) {
	if slices.ContainsFunc(raw.LabelIDs, func(label string) bool {
		return label == "DRAFT" || label == "SPAM" || label == "TRASH"
	}) {
		return message{}, false
	}
	headers := raw.Payload
	ownID := headers.header("message-id")
	from := parsePeople(headers.header("from"))
	millis, err := strconv.ParseInt(raw.InternalDate, 10, 64)
	if normalizeMessageID(ownID) == "" || len(from) == 0 || err != nil {
		return message{}, false
	}
	return message{
		rfcID:   normalizeMessageID(ownID),
		rootID:  threadRoot(headers.header("references"), headers.header("in-reply-to"), ownID),
		subject: decodeHeader(headers.header("subject")),
		body:    messageBody(raw.Payload.plainText()),
		from:    from[0],
		to:      append(parsePeople(headers.header("to")), parsePeople(headers.header("cc"))...),
		sentAt:  time.UnixMilli(millis).UTC(),
		bulk:    headers.header("list-unsubscribe") != "" || headers.header("list-id") != "",
	}, true
}

func recordID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return prefix + hex.EncodeToString(sum[:12])
}

// storeMessage files one message once per tenant. Mail that matches nobody
// is stored only when the mailbox keeps it.
func (s *Syncer) storeMessage(ctx context.Context, job *job, m message) error {
	found, wanted, err := s.filing(ctx, job, m, job.connection.AutoAddEmail)
	if err != nil || !wanted {
		return err
	}
	return s.write(ctx, job, m, found)
}

// filing says where a message belongs. It is false for one already stored
// and for one that matches nobody, unless the mailbox keeps those. It reads
// the headers only.
func (s *Syncer) filing(ctx context.Context, job *job, m message, mayAdd bool) (match, bool, error) {
	stored, exists, err := job.records.GetRecord(ctx, mail.Entity, recordID("gm_", m.rfcID))
	if err != nil || (exists && !isUnfiled(stored.Fields)) {
		return match{}, false, err
	}
	thread, err := job.records.IndexLookup(ctx, mail.Entity, mail.Thread, m.rootID, 0)
	if err != nil {
		return match{}, false, err
	}
	outbound := m.from.email == job.connection.Email
	replied := outbound
	for _, earlier := range thread {
		replied = replied || earlier.Fields[mail.From] == job.connection.Email
	}
	found, err := s.resolve(ctx, job, matchRequest{
		people:      append([]person{m.from}, m.to...),
		allowCreate: mayAdd && replied,
		source:      sourceGmail,
	})
	if err != nil {
		return match{}, false, err
	}
	for _, earlier := range thread { // a reply stays with its conversation
		if !found.empty() {
			break
		}
		found.accountID, _ = earlier.Fields["account_id"].(string)
		found.contactIDs = stringList(earlier.Fields[mail.Contacts])
	}
	if exists { // unfiled until now: it is moved, not stored again
		if !found.empty() {
			mail.Place(stored.Fields, found.contactIDs, found.accountID)
			_, err = job.records.PutRecord(ctx, mail.Entity, stored.ID, stored.Fields, sourceGmail)
		}
		return match{}, false, err
	}
	if found.empty() && job.connection.KeepUnmatched {
		if who, keep := job.ours.stranger(m); keep {
			found.unfiled = &who
			return found, true, nil
		}
	}
	return found, !found.empty(), nil
}

func (s *Syncer) write(ctx context.Context, job *job, m message, found match) error {
	outbound := m.from.email == job.connection.Email
	recipients := []string{}
	for _, p := range m.to {
		recipients = append(recipients, p.email)
	}
	direction := "inbound"
	if outbound {
		direction = "outbound"
	}
	at := m.sentAt.Format(time.RFC3339)
	fields := map[string]any{
		"type": mail.Type, "name": m.subject, "status": objects.StatusCompleted, "completed_at": at,
		mail.From: m.from.email, mail.To: joined(recipients), "description": mail.Preview(m.body),
		mail.At: at, mail.Thread: m.rootID, "direction": direction, "mailbox": job.connection.Email,
	}
	if m.subject == "" {
		fields["name"] = mail.NoSubject
	}
	mail.Place(fields, found.contactIDs, found.accountID)
	if found.unfiled != nil {
		fields[unfiledFrom] = found.unfiled.email
		if found.unfiled.name != "" {
			fields[unfiledName] = found.unfiled.name
		}
	}
	if job.connection.StoreBody {
		fields["description"], fields[mail.FullText] = m.body, true
	}
	_, err := job.records.PutRecord(ctx, mail.Entity, recordID("gm_", m.rfcID), fields, sourceGmail)
	return err
}

func joined(addresses []string) string { return strings.Join(addresses, mail.Between) }

func stringList(value any) []string {
	var out []string
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		for _, item := range list {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
	}
	return out
}
