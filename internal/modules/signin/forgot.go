package signin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/collector"
	"github.com/fastcrm/qcore/internal/platform"
)

// ResetURL is what emails a reset code when the operator has not said
// otherwise. It answers a GET with a 2xx status when it could send one now, and
// takes a POST of email and code.
const ResetURL = collector.URL + "/reset"

const (
	codeFor       = 15 * time.Minute // the email says so too: collector/src/worker.js
	codeTries     = 5
	codesAnHour   = 3 // for one address typed, whether or not it has an account
	resetYourself = "Reset it yourself instead, as shown below."
)

// A code works only together with the request it was asked with, which the page
// that asked holds and no email shows. So the codes a stranger asks for neither
// use up nor cancel the owner's, and what is stored here gives no code away.
const resetSchema = `CREATE TABLE IF NOT EXISTS m_signin_resets (
	request_hash TEXT PRIMARY KEY, code_hash TEXT NOT NULL, user_id TEXT NOT NULL,
	tries INTEGER NOT NULL DEFAULT 0, expires INTEGER NOT NULL)`

var errBadCode = platform.BadRequest("That code is wrong or no longer works. Check it, or ask for a new one.")

func codeHash(request, code string) string { return hashToken(request + " " + code) }

// canEmail tells the sign-in page whether to offer a code, and whether the
// makers are the ones who send it.
func (s *service) canEmail(*platform.Request) (any, error) {
	address := s.app.Config.ResetEmails
	return map[string]bool{"on": address != "", "makers": address == ResetURL}, nil
}

// forgot answers the same, and as fast, whether or not the address has an
// account: it asks the sender for every address whether it can send, and looks
// the account up only after answering. A send that fails is in the log.
func (s *service) forgot(r *platform.Request) (any, error) {
	address := s.app.Config.ResetEmails
	if address == "" {
		return nil, platform.Forbidden("reset emails are turned off on this CRM")
	}
	var in struct {
		Email string `json:"email"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	email, ok := CleanEmail(in.Email)
	if !ok {
		return nil, platform.BadRequest("That is not an email address. Check it and try again.")
	}
	if err := collector.Ready(r.Context(), address); err != nil {
		log.Printf("signin: no reset code can be sent now: %v", err)
		return nil, platform.Errorf(http.StatusBadGateway, "No email can be sent just now. %s", resetYourself)
	}
	if ok, wait := s.codes.Allow(email, codesAnHour, clock()); !ok {
		return nil, r.TooMany(wait, "too many codes for this address; try again later")
	}
	request, asked := randomToken(), clock()
	go func() {
		// Carried through though the page has its answer.
		if err := s.sendCode(context.WithoutCancel(r.Context()), address, email, request, asked); err != nil {
			log.Printf("signin: a reset code was not sent: %v", err)
		}
	}()
	return map[string]any{"request": request}, nil
}

func (s *service) sendCode(ctx context.Context, address, email, request string, asked time.Time) error {
	number, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%08d", number)
	found := false
	err = s.update(ctx, func(tx *sql.Tx) error {
		var u user
		if u, found, err = findUser(ctx, tx, "email", email); err != nil || !found {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM m_signin_resets WHERE expires <= ?`, asked.Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO m_signin_resets (request_hash, code_hash, user_id, expires) VALUES (?, ?, ?, ?)`,
			hashToken(request), codeHash(request, code), u.ID, asked.Add(codeFor).Unix())
		return err
	})
	if err != nil || !found {
		return err
	}
	return collector.Post(ctx, address, url.Values{"email": {email}, "code": {code}})
}

// useCode sets a new password with an emailed code, ends every other sign-in,
// and signs the person in. Every way a code can be wrong gets one answer.
func (s *service) useCode(r *platform.Request) (any, error) {
	var in struct {
		Request  string `json:"request"`
		Code     string `json:"code"`
		Password string `json:"new_password"`
	}
	if err := r.Decode(&in); err != nil {
		return nil, err
	}
	// Before the code is looked at, so that a weak password does not use a try.
	hash, err := hashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	code := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(in.Code))
	ctx := r.Context()
	var body map[string]any
	var u user
	err = s.update(ctx, func(tx *sql.Tx) error {
		var want, userID string
		err := tx.QueryRowContext(ctx, `SELECT code_hash, user_id FROM m_signin_resets WHERE request_hash = ? AND expires > ? AND tries < ?`,
			hashToken(in.Request), clock().Unix(), codeTries).Scan(&want, &userID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(codeHash(in.Request, code))) != 1 {
			_, err := tx.ExecContext(ctx, `UPDATE m_signin_resets SET tries = tries + 1 WHERE request_hash = ?`, hashToken(in.Request))
			return err
		}
		found := false
		if u, found, err = findUser(ctx, tx, "id", userID); err != nil || !found {
			return err
		}
		if err := setPassword(ctx, tx, u.ID, hash); err != nil {
			return err
		}
		if err := unlock(ctx, tx, u.Email); err != nil {
			return err
		}
		body, err = open(ctx, tx, u, session{})
		return err
	})
	if err != nil {
		return nil, err
	}
	if body == nil {
		return nil, errBadCode
	}
	signedOut(u.Email, "the password was reset with an emailed code, which ends every earlier sign-in")
	return body, nil
}
