package storagetest_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// Each test database is cloned from the migrated template and is its own:
// a library created in one is absent from the next.
func TestDatabasesAreMigratedAndIsolated(t *testing.T) {
	ctx := context.Background()
	first := storagetest.Open(t)
	if err := first.Ready(ctx); err != nil {
		t.Fatalf("cloned database is not ready: %v", err)
	}
	if _, err := first.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Only In The First"}); err != nil {
		t.Fatal(err)
	}
	second := storagetest.Open(t)
	libraries, err := second.ListLibraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, library := range libraries {
		if library.Name == "Only In The First" {
			t.Fatal("a test database saw another test database's rows")
		}
	}
}

// An empty database migrates on first open, as a fresh install does.
func TestEmptyDatabaseMigratesOnOpen(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.EmptyDSN(t)})
	if err != nil {
		t.Fatalf("fresh install: %v", err)
	}
	defer database.Close()
	if err := database.Ready(ctx); err != nil {
		t.Fatalf("fresh install is not ready: %v", err)
	}
}
