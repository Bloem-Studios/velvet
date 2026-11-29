package application

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestCatalogEventDispatcherRetainsFailedHandoffAndRecovers(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Dispatcher library"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	if _, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityTag, Name: "Queued change",
	}); err != nil {
		t.Fatalf("create catalog entity: %v", err)
	}

	extensionRoot := t.TempDir()
	registry, err := extensions.NewRegistry(extensionRoot)
	if err != nil {
		t.Fatalf("create extension registry: %v", err)
	}
	registryPath := filepath.Join(extensionRoot, "registry.json")
	if err := os.WriteFile(registryPath, []byte(`{"invalid":true}`), 0o600); err != nil {
		t.Fatalf("corrupt registry fixture: %v", err)
	}
	application := &Application{database: database, extensions: registry}
	application.dispatchCatalogEvents(ctx)
	events, err := database.ListPendingCatalogEvents(ctx, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("failed fan-out was not retained for retry: %#v %v", events, err)
	}

	if err := os.WriteFile(registryPath, []byte(`[]`), 0o600); err != nil {
		t.Fatalf("repair registry fixture: %v", err)
	}
	application.dispatchCatalogEvents(ctx)
	events, err = database.ListPendingCatalogEvents(ctx, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("successful retry did not acknowledge handoff: %#v %v", events, err)
	}
}
