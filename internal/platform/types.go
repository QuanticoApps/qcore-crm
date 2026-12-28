// Package platform is the seam every module plugs into: routes, sign-in,
// record hooks, storage and background jobs.
package platform

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"

	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/rstore"
)

// Access is what a route demands of the caller.
type Access int

const (
	// Public needs no credential. The handler authenticates the request itself
	// or serves data meant for anyone.
	Public Access = iota
	// SignedIn needs the signed-in owner of the organisation.
	SignedIn
)

// Principal is the authenticated caller.
type Principal struct {
	ID   string // user id
	Name string // recorded as created_by / updated_by
	Key  bool   // signed in with a long-lived key rather than a password
}

// Tenant is one organisation's storage.
type Tenant struct {
	ID      string
	Records *records.Service
	DB      rstore.Engine
	// Behind is why data from an earlier version is not in today's form yet, or
	// nil. Nothing may be written on its own while it is set.
	Behind error
}

// Error carries an HTTP status to the client.
type Error struct {
	Status  int
	Message string
	Details any
}

func (e *Error) Error() string { return e.Message }

// Errorf builds a client-visible error.
func Errorf(status int, format string, args ...any) error {
	return &Error{Status: status, Message: fmt.Sprintf(format, args...)}
}

// BadRequest, NotFound, Forbidden and Conflict are the common cases.
func BadRequest(format string, args ...any) error {
	return Errorf(http.StatusBadRequest, format, args...)
}
func NotFound(format string, args ...any) error {
	return Errorf(http.StatusNotFound, format, args...)
}
func Forbidden(format string, args ...any) error {
	return Errorf(http.StatusForbidden, format, args...)
}
func Conflict(format string, args ...any) error {
	return Errorf(http.StatusConflict, format, args...)
}

// Raw is a non-JSON response (the HTML page Google returns to).
type Raw struct {
	Status      int // 0 means 200
	ContentType string
	Header      http.Header
	Body        []byte
}

// Stream is a response written piece by piece, such as a large download.
// Once Write has begun the status is sent, so it can only stop short.
type Stream struct {
	ContentType string
	Header      http.Header
	Write       func(io.Writer) error
}

// Status sets a non-200 status on a JSON response.
type Status struct {
	Code int
	Body any
}

// Authenticator turns a bearer token into a user. The signin module provides it.
type Authenticator func(ctx context.Context, tenantID, token string) (Principal, bool, error)

// FieldGuard refuses the deletion of a field something else depends on.
type FieldGuard func(ctx context.Context, tx *sql.Tx, entity, field string) error

// Rename is a custom object, or one field of an object, taking a new stored
// name. Field is empty when the object itself is renamed.
type Rename struct {
	Entity, Field, To string
}

// Renamer moves whatever a module keeps under the old name, inside the
// transaction that renames it.
type Renamer func(ctx context.Context, tx *sql.Tx, rename Rename) error

// ObjectEvent is a custom object appearing or going away.
type ObjectEvent struct {
	Name    string // entity name
	Deleted bool
}
