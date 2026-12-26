package signin

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
)

// MakeOwner makes the first account, for email, with a temporary password. It
// is for a host with no command line to make it on: called before the server
// answers, it leaves no moment in which a visitor could make the account
// instead. It makes nothing when email is empty or an account exists, and
// then returns no password; exists says whether the CRM has an account.
func MakeOwner(ctx context.Context, app *platform.App, email string) (password string, exists bool, err error) {
	s := &service{app: app}
	email = strings.ToLower(strings.TrimSpace(email))
	owned := false
	err = s.view(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM m_signin_users)`).Scan(&exists); err != nil {
			return err
		}
		_, owned, err = findUser(ctx, tx, "email", email)
		return err
	})
	switch {
	case err != nil || email == "":
		return "", exists, err
	case exists && !owned:
		log.Printf("signin: the owner email is %s, but this CRM already has an account under another email; nothing was changed", email)
		return "", true, nil
	case exists:
		return "", true, nil
	case len(email) > 254 || !emailPattern.MatchString(email):
		return "", false, fmt.Errorf("the owner email %q is not an email address", email)
	}
	password = randomToken()[:16]
	hash, err := hashPassword(password)
	if err != nil {
		return "", false, err
	}
	const organisation = "My CRM"
	tenantID, err := s.createTenant(ctx, organisation)
	if err != nil {
		return "", false, err
	}
	u := user{ID: newID("usr"), Email: email, TenantID: tenantID, OrgName: organisation}
	err = s.update(ctx, func(tx *sql.Tx) error { return addUser(ctx, tx, u, hash) })
	return password, err == nil, err
}

func addUser(ctx context.Context, tx *sql.Tx, u user, hash string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO m_signin_users (id, email, password_hash, tenant_id, org_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, u.ID, u.Email, hash, u.TenantID, u.OrgName, clock().Unix())
	return err
}
