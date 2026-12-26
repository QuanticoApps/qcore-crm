package tenant

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/fastcrm/qcore/internal/rstore"
)

// Idle eviction bounds open file handles and memory across many tenants:
// engines unused for idleEvictionTTL are closed and transparently reopened
// on next use.
//
// Safety: eviction only happens with zero in-flight operations, inside the
// manager write lock, after removal from the runtime map — no new caller
// can reach the engine being closed.

const (
	defaultIdleEvictionTTL      = 5 * time.Minute
	defaultEvictionScanInterval = time.Minute
)

type trackedStore struct {
	inner        *rstore.Store
	mutex        sync.Mutex
	inflight     int
	lastActivity time.Time
	now          func() time.Time
}

func newTrackedStore(inner *rstore.Store) *trackedStore {
	return &trackedStore{inner: inner, lastActivity: time.Now(), now: time.Now}
}

func (t *trackedStore) begin() {
	t.mutex.Lock()
	t.inflight++
	t.mutex.Unlock()
}

func (t *trackedStore) finish() {
	t.mutex.Lock()
	t.inflight--
	t.lastActivity = t.now()
	t.mutex.Unlock()
}

func (t *trackedStore) View(ctx context.Context, fn func(*sql.Tx) error) error {
	t.begin()
	defer t.finish()
	return t.inner.View(ctx, fn)
}

func (t *trackedStore) Update(ctx context.Context, fn func(*sql.Tx) error) error {
	t.begin()
	defer t.finish()
	return t.inner.Update(ctx, fn)
}

func (t *trackedStore) Close() error {
	return t.inner.Close()
}

// evictable reports whether the engine is idle past the TTL with no
// operations in flight.
func (t *trackedStore) evictable(ttl time.Duration) bool {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return t.inflight == 0 && t.now().Sub(t.lastActivity) > ttl
}

// startEvictionJanitor runs until stop is closed, evicting idle tenant
// engines.
func (manager *Manager) startEvictionJanitor(stop <-chan struct{}, scanInterval, ttl time.Duration) {
	go func() {
		ticker := time.NewTicker(scanInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				manager.evictIdleRuntimes(ttl)
			}
		}
	}()
}

func (manager *Manager) evictIdleRuntimes(ttl time.Duration) int {
	evicted := 0
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.closed {
		return 0
	}
	for id, runtime := range manager.tenantRuntimes {
		tracked, isTracked := runtime.store.(*trackedStore)
		if !isTracked || !tracked.evictable(ttl) {
			continue
		}
		delete(manager.tenantRuntimes, id)
		tracked.Close()
		evicted++
	}
	return evicted
}
