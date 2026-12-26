package tenant

import (
	"context"
	"testing"
	"time"
)

func TestIdleEvictionAndTransparentReopen(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	ctx := context.Background()

	if _, err := manager.Provision(ctx, "evictme", "sqlite"); err != nil {
		t.Fatal(err)
	}
	service, _, err := manager.Service(ctx, "evictme")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PutRecord(ctx, "x", "one", map[string]any{"n": 1}, "test"); err != nil {
		t.Fatal(err)
	}

	// force eviction regardless of idle time by using a zero TTL — the
	// runtime was just used, but evictable(zero ttl) is true when idle
	evicted := manager.evictIdleRuntimes(0)
	if evicted != 1 {
		t.Fatalf("want 1 eviction, got %d", evicted)
	}
	if _, exists := manager.tenantRuntimes["evictme"]; exists {
		t.Fatal("runtime must be removed from the map")
	}

	// transparent reopen: data survives, no error
	serviceAgain, _, err := manager.Service(ctx, "evictme")
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	record, found, err := serviceAgain.GetRecord(ctx, "x", "one")
	if err != nil || !found {
		t.Fatalf("data must survive eviction+reopen: %v %v", found, err)
	}
	if record.Fields["n"] != 1.0 && record.Fields["n"] != 1 {
		t.Fatalf("record corrupted: %+v", record.Fields)
	}
}

func TestBusyTenantNeverEvicts(t *testing.T) {
	manager, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	ctx := context.Background()
	if _, err := manager.Provision(ctx, "busy", "sqlite"); err != nil {
		t.Fatal(err)
	}
	service, storeRef, err := manager.Service(ctx, "busy")
	if err != nil {
		t.Fatal(err)
	}
	_ = service

	// simulate an in-flight operation: begin without finish
	tracked := storeRef.(*trackedStore)
	tracked.begin()
	if evicted := manager.evictIdleRuntimes(0); evicted != 0 {
		t.Fatal("in-flight tenant must never evict")
	}
	tracked.finish()

	// recent activity also protects: non-zero TTL, just-used engine
	if evicted := manager.evictIdleRuntimes(time.Minute); evicted != 0 {
		t.Fatal("recently active tenant must not evict")
	}
}
