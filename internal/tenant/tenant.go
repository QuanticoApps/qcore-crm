package tenant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/fastcrm/qcore/internal/records"
	"github.com/fastcrm/qcore/internal/rstore"
)

var (
	ErrInvalidTenantID     = errors.New("invalid tenant id")
	ErrInvalidTenantEngine = errors.New("invalid tenant engine")
	ErrTenantAlreadyExists = errors.New("tenant already exists")
	ErrUnknownTenant       = errors.New("unknown tenant")
	ErrManagerClosed       = errors.New("tenant manager closed")
	tenantIDPattern        = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
)

type TenantInfo struct {
	ID        string    `json:"id"`
	Engine    string    `json:"engine"`
	CreatedAt time.Time `json:"created_at"`
}

type Manager struct {
	dataDir        string
	masterStore    *rstore.Store
	mutex          sync.RWMutex
	tenantRuntimes map[string]*tenantRuntime
	closed         bool
	evictionStop   chan struct{}
}

type tenantRuntime struct {
	service *records.Service
	store   rstore.Engine
}

func NewManager(dataDir string) (*Manager, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create tenant data directory %q: %w", dataDir, err)
	}
	masterStore, err := rstore.Open(filepath.Join(dataDir, "_master.db"))
	if err != nil {
		return nil, fmt.Errorf("open tenant registry: %w", err)
	}
	manager := &Manager{
		dataDir:        dataDir,
		masterStore:    masterStore,
		tenantRuntimes: make(map[string]*tenantRuntime),
		evictionStop:   make(chan struct{}),
	}
	manager.startEvictionJanitor(manager.evictionStop, defaultEvictionScanInterval, defaultIdleEvictionTTL)
	return manager, nil
}

func validateTenantID(id string) error {
	if id == "_master" || id == "_platform" || !tenantIDPattern.MatchString(id) {
		return fmt.Errorf("%w %q: use 1-64 lowercase alphanumeric, dash, or underscore characters; _master and _platform are reserved", ErrInvalidTenantID, id)
	}
	return nil
}

// The blob engines are gone: sqlite is the only engine, now relational.
func validateTenantEngine(engine string) error {
	if engine != "sqlite" {
		return fmt.Errorf("%w %q: want sqlite (the blob engines were removed in the relational migration)", ErrInvalidTenantEngine, engine)
	}
	return nil
}

func encodeTenantInfo(info TenantInfo) ([]byte, error) {
	data, err := json.Marshal(info)
	if err != nil {
		return nil, fmt.Errorf("encode tenant %q: %w", info.ID, err)
	}
	return data, nil
}

func decodeTenantInfo(data []byte) (TenantInfo, error) {
	var info TenantInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return TenantInfo{}, fmt.Errorf("decode tenant registry entry: %w", err)
	}
	return info, nil
}

func (manager *Manager) Provision(ctx context.Context, id, engine string) (TenantInfo, error) {
	if err := validateTenantID(id); err != nil {
		return TenantInfo{}, err
	}
	if err := validateTenantEngine(engine); err != nil {
		return TenantInfo{}, err
	}
	info := TenantInfo{ID: id, Engine: engine, CreatedAt: time.Now().UTC()}
	data, err := encodeTenantInfo(info)
	if err != nil {
		return TenantInfo{}, err
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.closed {
		return TenantInfo{}, ErrManagerClosed
	}
	err = manager.masterStore.Update(ctx, func(tx *sql.Tx) error {
		var existing int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tenants WHERE id = ?`, id).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return fmt.Errorf("%w: %q", ErrTenantAlreadyExists, id)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tenants (id, info) VALUES (?, ?)`, id, string(data))
		return err
	})
	if err != nil {
		return TenantInfo{}, err
	}
	return info, nil
}

func (manager *Manager) readTenantInfo(ctx context.Context, id string) (TenantInfo, bool, error) {
	var info TenantInfo
	found := false
	err := manager.masterStore.View(ctx, func(tx *sql.Tx) error {
		var encoded string
		err := tx.QueryRowContext(ctx, `SELECT info FROM tenants WHERE id = ?`, id).Scan(&encoded)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		decoded, err := decodeTenantInfo([]byte(encoded))
		if err != nil {
			return err
		}
		info = decoded
		found = true
		return nil
	})
	return info, found, err
}

func (manager *Manager) List(ctx context.Context) ([]TenantInfo, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.closed {
		return nil, ErrManagerClosed
	}
	tenants := []TenantInfo{}
	err := manager.masterStore.View(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT info FROM tenants ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var encoded string
			if err := rows.Scan(&encoded); err != nil {
				return err
			}
			info, err := decodeTenantInfo([]byte(encoded))
			if err != nil {
				return err
			}
			tenants = append(tenants, info)
		}
		return rows.Err()
	})
	return tenants, err
}

func (manager *Manager) Get(ctx context.Context, id string) (TenantInfo, bool, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.closed {
		return TenantInfo{}, false, ErrManagerClosed
	}
	return manager.readTenantInfo(ctx, id)
}

func (manager *Manager) Service(ctx context.Context, id string) (*records.Service, rstore.Engine, error) {
	manager.mutex.RLock()
	if !manager.closed {
		if runtime, exists := manager.tenantRuntimes[id]; exists {
			manager.mutex.RUnlock()
			return runtime.service, runtime.store, nil
		}
	}
	manager.mutex.RUnlock()

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.closed {
		return nil, nil, ErrManagerClosed
	}
	runtime, exists := manager.tenantRuntimes[id]
	if exists {
		return runtime.service, runtime.store, nil
	}
	_, found, err := manager.readTenantInfo(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, fmt.Errorf("%w: %q", ErrUnknownTenant, id)
	}
	tenantStore, err := rstore.Open(filepath.Join(manager.dataDir, id+".db"))
	if err != nil {
		return nil, nil, fmt.Errorf("open database for tenant %q: %w", id, err)
	}
	tracked := newTrackedStore(tenantStore)
	runtime = &tenantRuntime{
		service: records.NewService(tracked),
		store:   tracked,
	}
	manager.tenantRuntimes[id] = runtime
	return runtime.service, runtime.store, nil
}

func (manager *Manager) Close() error {
	manager.mutex.Lock()
	if manager.closed {
		manager.mutex.Unlock()
		return nil
	}
	manager.closed = true
	close(manager.evictionStop)
	runtimes := make([]*tenantRuntime, 0, len(manager.tenantRuntimes))
	for _, runtime := range manager.tenantRuntimes {
		runtimes = append(runtimes, runtime)
	}
	manager.tenantRuntimes = make(map[string]*tenantRuntime)
	masterStore := manager.masterStore
	manager.mutex.Unlock()

	var closeErrors []error
	for _, runtime := range runtimes {
		if tracked, isTracked := runtime.store.(*trackedStore); isTracked {
			if err := tracked.Close(); err != nil {
				closeErrors = append(closeErrors, err)
			}
		}
	}
	if err := masterStore.Close(); err != nil {
		closeErrors = append(closeErrors, err)
	}
	return errors.Join(closeErrors...)
}
