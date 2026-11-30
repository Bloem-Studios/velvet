package storage_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestStorageOpenRunsForkMigrations(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.EmptyDSN(t)})
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	var exists bool
	if err := database.BloemSQL().QueryRowContext(ctx,
		`SELECT to_regclass('bloem_play_log') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("look up bloem_play_log: %v", err)
	}
	if !exists {
		t.Fatal("storage.Open did not create bloem_play_log")
	}
}
