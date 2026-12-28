package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/rstore"
	"github.com/fastcrm/qcore/internal/tenant"
)

const maxBodyBytes = 16 << 20

// maxBadTokens is how many wrong or expired tokens one visitor may send a
// minute before being refused outright.
const maxBadTokens = 30

// Config is the server configuration modules may read.
type Config struct {
	DataDir string
	// OpenSignup lets anyone create an organisation at /v1/auth/register.
	OpenSignup bool
	// ClientIPHeader names the header in which a reverse proxy puts the
	// visitor's address. Set it only when the proxy always writes it.
	ClientIPHeader string
	// ResetEmails is the web address that emails password reset codes, or ""
	// when none are sent.
	ResetEmails string
}

// Route describes one registered route.
type Route struct {
	Method string
	Path   string
	Access Access
}

// Handler serves a tenant or global route.
type Handler func(r *Request) (any, error)

type job struct {
	name  string
	every time.Duration
	run   func(ctx context.Context, t *Tenant) error
	last  map[string]time.Time
}

// App is the module host.
type App struct {
	Config  Config
	Manager *tenant.Manager

	badTokens      *Limiter
	mux            *http.ServeMux
	routes         []Route
	tenantDDL      []string
	globalDDL      []string
	hooks          []func(*Tenant) records.Hook
	jobs           []*job
	authenticate   Authenticator
	setups         []func(context.Context, *Tenant) error
	steps          []step
	objectWatchers []func(context.Context, *Tenant, ObjectEvent) error
	fieldGuards    []FieldGuard
	renamers       []Renamer

	mutex    sync.Mutex
	prepared map[string]*records.Service
	behind   map[string]error // tenants whose stored data is not up to date
	global   *rstore.Store

	finishing atomic.Bool // a one-time step is running
}

// Module registers one area's routes, tables, hooks and jobs.
type Module func(*App)

// New builds an app over a tenant manager and registers the modules.
func New(manager *tenant.Manager, config Config, modules ...Module) (*App, error) {
	app := &App{
		Config: config, Manager: manager, mux: http.NewServeMux(),
		badTokens: NewLimiter(time.Minute),
		prepared:  map[string]*records.Service{},
		behind:    map[string]error{},
	}
	app.TenantTables(`CREATE TABLE IF NOT EXISTS m_platform_steps (name TEXT PRIMARY KEY)`)
	for _, module := range modules {
		module(app)
	}
	global, err := rstore.Open(filepath.Join(config.DataDir, "_platform.db"))
	if err != nil {
		return nil, fmt.Errorf("open platform database: %w", err)
	}
	app.global = global
	if err := applyDDL(context.Background(), global, app.globalDDL); err != nil {
		return nil, fmt.Errorf("platform tables: %w", err)
	}
	return app, nil
}

// Close releases the database the app opened.
func (a *App) Close() error { return a.global.Close() }

// Global is the cross-tenant database (users and sessions).
func (a *App) Global() rstore.Engine { return a.global }

// ServeHTTP serves every module route.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.mux.ServeHTTP(w, r) }

// TenantTables and GlobalTables declare idempotent DDL (CREATE TABLE IF NOT
// EXISTS ...). Prefix table names with the module name.
func (a *App) TenantTables(ddl ...string) { a.tenantDDL = append(a.tenantDDL, ddl...) }
func (a *App) GlobalTables(ddl ...string) { a.globalDDL = append(a.globalDDL, ddl...) }

// Hook adds a record hook to every tenant.
func (a *App) Hook(build func(*Tenant) records.Hook) { a.hooks = append(a.hooks, build) }

// OnSetup adds a step to installing the standard CRM in a tenant. Steps run in
// module order and must be safe to repeat.
func (a *App) OnSetup(fn func(context.Context, *Tenant) error) { a.setups = append(a.setups, fn) }

// Setup installs the standard CRM: objects and every module's defaults.
func (a *App) Setup(ctx context.Context, t *Tenant) error {
	if err := a.setUp(ctx, t); err != nil {
		return err
	}
	late := a.takeSteps(ctx, t)
	a.mutex.Lock()
	defer a.mutex.Unlock()
	a.behind[t.ID] = late
	return nil
}

func (a *App) setUp(ctx context.Context, t *Tenant) error {
	for _, setup := range a.setups {
		if err := setup(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// OnObject is told when a custom object is created or deleted.
func (a *App) OnObject(fn func(context.Context, *Tenant, ObjectEvent) error) {
	a.objectWatchers = append(a.objectWatchers, fn)
}

// ObjectChanged tells the watchers. Never call it inside a transaction.
func (a *App) ObjectChanged(ctx context.Context, t *Tenant, event ObjectEvent) error {
	for _, watch := range a.objectWatchers {
		if err := watch(ctx, t, event); err != nil {
			return err
		}
	}
	return nil
}

// OnRename adds a step to renaming a custom object or field.
func (a *App) OnRename(fn Renamer) { a.renamers = append(a.renamers, fn) }

// Renamed tells every module, inside the renaming transaction.
func (a *App) Renamed(ctx context.Context, tx *sql.Tx, rename Rename) error {
	for _, follow := range a.renamers {
		if err := follow(ctx, tx, rename); err != nil {
			return err
		}
	}
	return nil
}

// Job runs fn for every tenant about once per interval.
func (a *App) Job(name string, every time.Duration, fn func(context.Context, *Tenant) error) {
	a.jobs = append(a.jobs, &job{name: name, every: every, run: fn, last: map[string]time.Time{}})
}

// Authenticate sets how a bearer token is turned into a user.
func (a *App) Authenticate(fn Authenticator) { a.authenticate = fn }

// GuardField adds a check that can refuse the deletion of a field.
func (a *App) GuardField(fn FieldGuard) { a.fieldGuards = append(a.fieldGuards, fn) }

// FieldInUse reports why a field cannot be deleted, or nil.
func (a *App) FieldInUse(ctx context.Context, tx *sql.Tx, entity, field string) error {
	for _, guard := range a.fieldGuards {
		if err := guard(ctx, tx, entity, field); err != nil {
			return err
		}
	}
	return nil
}

func applyDDL(ctx context.Context, engine rstore.Engine, ddl []string) error {
	if len(ddl) == 0 {
		return nil
	}
	return engine.Update(ctx, func(tx *sql.Tx) error {
		for _, statement := range ddl {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("%w in: %s", err, statement)
			}
		}
		return nil
	})
}

// Tenant opens a tenant with the modules' tables and hooks in place.
func (a *App) Tenant(ctx context.Context, id string) (*Tenant, error) {
	service, engine, err := a.Manager.Service(ctx, id)
	if errors.Is(err, tenant.ErrUnknownTenant) {
		return nil, NotFound("unknown tenant")
	}
	if err != nil {
		return nil, err
	}
	a.mutex.Lock()
	defer a.mutex.Unlock()
	t := &Tenant{ID: id, Records: service, DB: engine}
	if a.prepared[id] != service {
		if err := applyDDL(ctx, engine, a.tenantDDL); err != nil {
			return nil, err
		}
		for _, build := range a.hooks {
			service.Use(build(t))
		}
		a.prepared[id] = service
		a.behind[id] = a.catchUp(ctx, t)
	}
	t.Behind = a.behind[id]
	return t, nil
}

// Provision creates a tenant.
func (a *App) Provision(ctx context.Context, id string) error {
	_, err := a.Manager.Provision(ctx, id, "sqlite")
	return err
}

// Handle registers a tenant route under /v1/t/{tenant}.
func (a *App) Handle(method, path string, access Access, handler Handler) {
	a.register(method, "/v1/t/{tenant}"+path, access, handler)
}

// Route registers a route at an absolute path (global or public pages). If
// the path has a {tenant} wildcard the request carries that tenant.
func (a *App) Route(method, path string, access Access, handler Handler) {
	a.register(method, path, access, handler)
}

func (a *App) register(method, path string, access Access, handler Handler) {
	a.routes = append(a.routes, Route{method, path, access})
	needsTenant := strings.Contains(path, "{tenant}")
	a.mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, r *http.Request) {
		request := &Request{Request: r, W: w, App: a}
		if needsTenant {
			t, err := a.openFor(w, r)
			if err != nil {
				writeError(w, err)
				return
			}
			request.Tenant = t
		}
		guesser := request.ClientIP()
		if access != Public {
			if over, wait := a.badTokens.Over(guesser, maxBadTokens, time.Now()); over {
				writeError(w, request.TooMany(wait, "too many failed requests; try again shortly"))
				return
			}
		}
		principal, err := a.Authorize(r.Context(), request.Tenant, BearerToken(r), access)
		if err != nil {
			var refusal *Error
			if BearerToken(r) != "" && errors.As(err, &refusal) && refusal.Status == http.StatusUnauthorized {
				a.badTokens.Allow(guesser, maxBadTokens, time.Now())
			}
			writeError(w, err)
			return
		}
		request.Principal = principal
		request.Request = r.WithContext(records.WithActor(r.Context(), principal.Name))
		r = request.Request
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		result, err := handler(request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeResult(w, result)
	})
}

// Routes lists everything modules registered.
func (a *App) Routes() []Route { return slices.Clone(a.routes) }

// BearerToken extracts the Authorization bearer token.
func BearerToken(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == r.Header.Get("Authorization") {
		return ""
	}
	return token
}

// Authorize identifies the caller. Every route but a public one needs a
// signed-in user of the tenant; t is nil on global routes.
func (a *App) Authorize(ctx context.Context, t *Tenant, token string, access Access) (Principal, error) {
	if access == Public {
		return Principal{Name: "public"}, nil
	}
	tenantID := ""
	if t != nil {
		tenantID = t.ID
	}
	if token != "" && a.authenticate != nil {
		principal, ok, err := a.authenticate(ctx, tenantID, token)
		if err != nil || ok {
			return principal, err
		}
	}
	return Principal{}, Errorf(http.StatusUnauthorized, "missing or invalid credentials")
}

// Request is one call to a module route.
type Request struct {
	*http.Request
	W         http.ResponseWriter
	App       *App
	Tenant    *Tenant // nil on global routes
	Principal Principal
}

// Decode reads a JSON body.
func (r *Request) Decode(destination any) error {
	if err := json.NewDecoder(r.Body).Decode(destination); err != nil {
		if errors.Is(err, io.EOF) {
			return BadRequest("request body is required")
		}
		return BadRequest("invalid JSON body: %v", err)
	}
	return nil
}

// Int reads an integer query parameter, or fallback.
func (r *Request) Int(name string, fallback int) int {
	if value, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
		return value
	}
	return fallback
}

// ClientIP is the peer address, or the one in Config.ClientIPHeader. In a
// list such as X-Forwarded-For only the last entry is the proxy's own.
func (r *Request) ClientIP() string {
	if name := r.App.Config.ClientIPHeader; name != "" {
		values := strings.Split(strings.Join(r.Header.Values(name), ","), ",")
		if address := net.ParseIP(strings.TrimSpace(values[len(values)-1])); address != nil {
			return address.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeResult(w http.ResponseWriter, result any) {
	status := http.StatusOK
	switch value := result.(type) {
	case Raw:
		for name, values := range value.Header {
			w.Header()[name] = values
		}
		if value.ContentType != "" {
			w.Header().Set("Content-Type", value.ContentType)
		}
		if value.Status != 0 {
			status = value.Status
		}
		w.WriteHeader(status)
		_, _ = w.Write(value.Body)
		return
	case Stream:
		for name, values := range value.Header {
			w.Header()[name] = values
		}
		w.Header().Set("Content-Type", value.ContentType)
		if err := value.Write(w); err != nil {
			log.Printf("stream cut short: %v", err)
		}
		return
	case Status:
		status, result = value.Code, value.Body
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status != http.StatusNoContent {
		_ = json.NewEncoder(w).Encode(result)
	}
}

// ErrorResponse maps an error to the status and body a client sees.
func ErrorResponse(err error) (int, map[string]any) {
	var platformError *Error
	var rejected *records.Rejected
	var violation *records.SchemaViolation
	switch {
	case errors.As(err, &platformError):
		return platformError.Status, errorBody(platformError.Message, platformError.Details)
	case errors.As(err, &rejected):
		return rejected.Status, errorBody(rejected.Message, rejected.Details)
	case errors.Is(err, records.ErrRelationViolation), errors.Is(err, records.ErrDeleteProtected):
		return http.StatusConflict, errorBody(err.Error(), nil)
	case errors.As(err, &violation):
		return http.StatusBadRequest, errorBody(violation.Error(), violation.Fields)
	}
	log.Printf("internal error: %v", err)
	return http.StatusInternalServerError, errorBody("internal error", nil)
}

func errorBody(message string, details any) map[string]any {
	body := map[string]any{"error": message}
	if details != nil {
		body["details"] = details
	}
	return body
}

func writeError(w http.ResponseWriter, err error) {
	status, body := ErrorResponse(err)
	writeResult(w, Status{status, body})
}

// RunJobs runs due jobs until the context ends.
func (a *App) RunJobs(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		a.RunDueJobs(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunDueJobs runs every job that is due at now, once per tenant.
func (a *App) RunDueJobs(ctx context.Context, now time.Time) {
	if len(a.jobs) == 0 {
		return
	}
	tenants, err := a.Manager.List(ctx)
	if err != nil {
		log.Printf("jobs: list tenants: %v", err)
		return
	}
	for _, info := range tenants {
		for _, j := range a.jobs {
			if now.Sub(j.last[info.ID]) < j.every {
				continue
			}
			j.last[info.ID] = now
			t, err := a.Tenant(ctx, info.ID)
			if err == nil {
				err = j.run(ctx, t)
			}
			if err != nil {
				log.Printf("job %s for %s: %v", j.name, info.ID, err)
			}
		}
	}
}
