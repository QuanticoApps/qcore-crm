package tenant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dataDir := t.TempDir()
	manager, err := NewManager(dataDir)
	if err != nil {
		t.Fatalf("open tenant manager: %v", err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil && !errors.Is(err, ErrManagerClosed) {
			t.Errorf("close tenant manager: %v", err)
		}
	})
	return manager, dataDir
}

func TestProvisionValidatesTenantID(t *testing.T) {
	manager, _ := openTestManager(t)
	ctx := context.Background()
	invalidIDs := []string{"", "_master", "Upper", "slash/tenant", "dot.tenant", "space tenant", strings.Repeat("a", 65)}
	for _, id := range invalidIDs {
		if _, err := manager.Provision(ctx, id, "sqlite"); !errors.Is(err, ErrInvalidTenantID) {
			t.Errorf("provision id %q error = %v, want ErrInvalidTenantID", id, err)
		}
	}
}

func TestProvisionValidatesEngineAndRejectsDuplicates(t *testing.T) {
	manager, _ := openTestManager(t)
	ctx := context.Background()
	if _, err := manager.Provision(ctx, "acme", "postgres"); !errors.Is(err, ErrInvalidTenantEngine) {
		t.Fatalf("provision invalid engine error = %v, want ErrInvalidTenantEngine", err)
	}
	info, err := manager.Provision(ctx, "acme", "sqlite")
	if err != nil {
		t.Fatalf("provision tenant: %v", err)
	}
	if info.ID != "acme" || info.Engine != "sqlite" || info.CreatedAt.IsZero() {
		t.Fatalf("unexpected tenant info: %+v", info)
	}
	if _, err := manager.Provision(ctx, "acme", "sqlite"); !errors.Is(err, ErrTenantAlreadyExists) {
		t.Fatalf("duplicate provision error = %v, want ErrTenantAlreadyExists", err)
	}
}

func TestProvisionDoesNotCreateTenantDatabaseFile(t *testing.T) {
	manager, dataDir := openTestManager(t)
	if _, err := manager.Provision(context.Background(), "lazy", "sqlite"); err != nil {
		t.Fatalf("provision tenant: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "lazy.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tenant database stat error = %v, want not exist", err)
	}
}

func TestServiceLazyOpensCachesAndIsolatesTenants(t *testing.T) {
	manager, dataDir := openTestManager(t)
	ctx := context.Background()
	if _, err := manager.Provision(ctx, "bolt", "sqlite"); err != nil {
		t.Fatalf("provision bbolt tenant: %v", err)
	}
	if _, err := manager.Provision(ctx, "sql", "sqlite"); err != nil {
		t.Fatalf("provision sqlite tenant: %v", err)
	}
	if _, _, err := manager.Service(ctx, "missing"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown tenant service error = %v, want ErrUnknownTenant", err)
	}

	boltService, boltConnector, err := manager.Service(ctx, "bolt")
	if err != nil {
		t.Fatalf("open bbolt tenant service: %v", err)
	}
	cachedBoltService, cachedBoltConnector, err := manager.Service(ctx, "bolt")
	if err != nil {
		t.Fatalf("open cached bbolt tenant service: %v", err)
	}
	if cachedBoltService != boltService || cachedBoltConnector != boltConnector {
		t.Fatal("tenant service and connector were not cached")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "bolt.db")); err != nil {
		t.Fatalf("bbolt tenant database was not created on first open: %v", err)
	}

	sqlService, _, err := manager.Service(ctx, "sql")
	if err != nil {
		t.Fatalf("open sqlite tenant service: %v", err)
	}
	if _, err := boltService.PutRecord(ctx, "contacts", "same", map[string]any{"engine": "sqlite"}, "test"); err != nil {
		t.Fatalf("put bbolt tenant record: %v", err)
	}
	if _, err := sqlService.PutRecord(ctx, "contacts", "same", map[string]any{"engine": "sqlite"}, "test"); err != nil {
		t.Fatalf("put sqlite tenant record: %v", err)
	}
	boltRecord, found, err := boltService.GetRecord(ctx, "contacts", "same")
	if err != nil || !found {
		t.Fatalf("read bbolt tenant record: found=%v err=%v", found, err)
	}
	sqlRecord, found, err := sqlService.GetRecord(ctx, "contacts", "same")
	if err != nil || !found {
		t.Fatalf("read sqlite tenant record: found=%v err=%v", found, err)
	}
	if boltRecord.Fields["engine"] != "sqlite" || sqlRecord.Fields["engine"] != "sqlite" {
		t.Fatalf("tenant records leaked across engines: bolt=%v sql=%v", boltRecord.Fields, sqlRecord.Fields)
	}
}

func TestRegistryPersistsAcrossManagerReopen(t *testing.T) {
	dataDir := t.TempDir()
	ctx := context.Background()
	firstManager, err := NewManager(dataDir)
	if err != nil {
		t.Fatalf("open first manager: %v", err)
	}
	provisioned, err := firstManager.Provision(ctx, "persisted", "sqlite")
	if err != nil {
		t.Fatalf("provision tenant: %v", err)
	}
	if err := firstManager.Close(); err != nil {
		t.Fatalf("close first manager: %v", err)
	}

	secondManager, err := NewManager(dataDir)
	if err != nil {
		t.Fatalf("open second manager: %v", err)
	}
	defer secondManager.Close()
	stored, found, err := secondManager.Get(ctx, "persisted")
	if err != nil || !found {
		t.Fatalf("get persisted tenant: found=%v err=%v", found, err)
	}
	if stored.ID != provisioned.ID || stored.Engine != provisioned.Engine || !stored.CreatedAt.Equal(provisioned.CreatedAt) {
		t.Fatalf("persisted tenant = %+v, want %+v", stored, provisioned)
	}
	tenants, err := secondManager.List(ctx)
	if err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	if len(tenants) != 1 || tenants[0].ID != "persisted" {
		t.Fatalf("listed tenants = %+v", tenants)
	}
}
