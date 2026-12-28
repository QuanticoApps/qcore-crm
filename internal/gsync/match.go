package gsync

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/fastcrm/qcore/internal/records"
)

// Which records a message is filed on: contacts with one of the
// people's addresses; else the account behind their dominant work domain;
// and, only when the mailbox allows adding, a new account and contact.
// Our own people, robots and free-mail domains are never added.

var automatedLocal = []string{
	"noreply", "no-reply", "donotreply", "do-not-reply", "notifications", "notification",
	"mailer-daemon", "postmaster", "bounce", "bounces", "auto-confirm", "automated",
	"calendar-invite", "calendar", "invite", "invites", "invitations", "meetings", "scheduling",
	"booking", "bookings", "reply", "support", "help", "hello", "info", "contact", "sales",
	"billing", "accounts", "team",
}

var opaqueLocal = regexp.MustCompile(`^((c_)?[0-9a-f]{24,}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

var freeMail = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true,
	"live.com": true, "msn.com": true, "yahoo.com": true, "yahoo.co.uk": true, "ymail.com": true,
	"icloud.com": true, "me.com": true, "mac.com": true, "aol.com": true, "proton.me": true,
	"protonmail.com": true, "gmx.com": true, "gmx.de": true, "mail.com": true, "zoho.com": true,
	"yandex.com": true, "fastmail.com": true, "hey.com": true, "qq.com": true, "163.com": true,
	"comcast.net": true, "verizon.net": true, "att.net": true,
}

func domainOf(email string) string {
	_, domain, _ := strings.Cut(email, "@")
	return domain
}

func isRobot(email string) bool {
	local, domain, found := strings.Cut(email, "@")
	if !found || local == "" || !strings.Contains(domain, ".") {
		return true
	}
	if opaqueLocal.MatchString(local) {
		return true
	}
	for _, pattern := range automatedLocal {
		rest, matched := strings.CutPrefix(local, pattern)
		if matched && (rest == "" || strings.ContainsRune("-+_", rune(rest[0]))) {
			return true
		}
	}
	return false
}

// identity is who "we" are for a tenant, and the domains it wants skipped.
type identity struct {
	addresses, domains map[string]bool
	own                map[string]bool // our work domains, without the skipped ones
}

func identityOf(connections []Connection) identity {
	ours := identity{addresses: map[string]bool{}, domains: map[string]bool{}, own: map[string]bool{}}
	for _, connection := range connections {
		ours.addresses[connection.Email] = true
		if domain := domainOf(connection.Email); !freeMail[domain] {
			ours.domains[domain], ours.own[domain] = true, true
		}
		for _, domain := range connection.SkipDomains {
			ours.domains[domain] = true
		}
	}
	return ours
}

func (i identity) external(people []person) []person {
	var out []person
	seen := map[string]bool{}
	for _, p := range people {
		if seen[p.email] || i.addresses[p.email] || i.domains[domainOf(p.email)] || isRobot(p.email) {
			continue
		}
		seen[p.email] = true
		out = append(out, p)
	}
	return out
}

// dominantDomain is the work domain most of the people share, or "".
func dominantDomain(people []person) string {
	counts := map[string]int{}
	best := ""
	for _, p := range people {
		domain := domainOf(p.email)
		if freeMail[domain] {
			continue
		}
		counts[domain]++
		if counts[domain] > counts[best] {
			best = domain
		}
	}
	return best
}

func capitalize(word string) string {
	runes := []rune(word)
	if len(runes) > 0 {
		runes[0] = unicode.ToUpper(runes[0])
	}
	return string(runes)
}

// splitName reads "Ada Lovelace" or "Lovelace, Ada", else the address's words.
func splitName(name, email string) (first, last string) {
	name = strings.Join(strings.Fields(name), " ")
	if name != "" && !strings.Contains(name, "@") {
		if family, given, found := strings.Cut(name, ","); found && strings.TrimSpace(given) != "" {
			return strings.TrimSpace(given), strings.TrimSpace(family)
		}
		first, last, _ = strings.Cut(name, " ")
	} else {
		local, _, _ := strings.Cut(email, "@")
		words := strings.FieldsFunc(local, func(r rune) bool { return strings.ContainsRune("._-", r) })
		for i := range words {
			words[i] = capitalize(words[i])
		}
		if len(words) == 0 {
			return "", email
		}
		first, last = words[0], strings.Join(words[1:], " ")
	}
	if last == "" { // contacts require a last name
		return "", first
	}
	return first, last
}

type match struct {
	contactIDs []string
	accountID  string
	unfiled    *person // who it is with, when it matches nobody and is kept all the same
}

func (m match) empty() bool { return len(m.contactIDs) == 0 && m.accountID == "" }

type matchRequest struct {
	people      []person
	allowCreate bool
	source      string
}

func (s *Syncer) resolve(ctx context.Context, job *job, request matchRequest) (match, error) {
	external := job.ours.external(request.people)
	if len(external) == 0 {
		return match{}, nil
	}
	// Two mailboxes of one tenant must not add the same person twice.
	defer s.lock(job.connection.Tenant, "match")()

	var found match
	for _, p := range external {
		contacts, err := lookup(ctx, job.records, "contacts", "email", p.email, p.written)
		if err != nil {
			return match{}, err
		}
		if len(contacts) == 0 {
			continue
		}
		found.contactIDs = append(found.contactIDs, contacts[0].ID)
		// Someone added by hand since being refused is no longer skipped.
		if _, err := s.state.unskip(ctx, job.connection.Tenant, p.email); err != nil {
			return match{}, err
		}
		if found.accountID == "" {
			found.accountID, _ = contacts[0].Fields["account_id"].(string)
		}
	}
	if len(found.contactIDs) > 0 {
		return found, nil
	}

	domain := dominantDomain(external)
	if domain == "" {
		return match{}, nil
	}
	accounts, err := lookup(ctx, job.records, "accounts", "domain", domain, "www."+domain)
	if err != nil {
		return match{}, err
	}
	if len(accounts) > 0 {
		found.accountID = accounts[0].ID
	}
	if !request.allowCreate {
		return found, nil
	}
	lead := external[slices.IndexFunc(external, func(p person) bool { return domainOf(p.email) == domain })]
	accountID, contactID, err := add(ctx, job.records, lead, found.accountID, request.source)
	found.accountID = accountID
	if err != nil {
		return found, s.remember(ctx, job.connection.Tenant, lead, err)
	}
	found.contactIDs = []string{contactID}
	_, err = s.state.unskip(ctx, job.connection.Tenant, lead.email)
	return found, err
}

// lookup returns the records whose field is the first value that has any.
func lookup(ctx context.Context, service *records.Service, entity, field string, values ...string) ([]records.Record, error) {
	for _, value := range values {
		found, err := service.IndexLookup(ctx, entity, field, value, 1)
		if err != nil {
			return nil, fmt.Errorf("look up %s by %s: %w", entity, field, err)
		}
		if len(found) > 0 {
			return found, nil
		}
	}
	return nil, nil
}
