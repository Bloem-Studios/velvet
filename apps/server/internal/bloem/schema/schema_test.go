// External package: storage imports schema, so an internal test that imports
// storagetest (which imports storage) would be an import cycle.
package schema_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/bloem/schema"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

var bloemTables = []string{
	"bloem_account_profiles",
	"bloem_playback_session_context",
	"bloem_play_log",
	"bloem_play_log_sessions",
}

func openRaw(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open raw database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRowContext(context.Background(),
		`SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		t.Fatalf("look up table %s: %v", name, err)
	}
	return exists
}

func forkVersionRows(t *testing.T, db *sql.DB) (maxVersion int64, count int64) {
	t.Helper()
	if err := db.QueryRowContext(context.Background(),
		`SELECT COALESCE(MAX(version), 0), COUNT(*) FROM bloem_schema_migrations`).Scan(&maxVersion, &count); err != nil {
		t.Fatalf("read bloem_schema_migrations: %v", err)
	}
	return maxVersion, count
}

func TestMigrateCreatesTablesAndRecordsVersion(t *testing.T) {
	db := openRaw(t, storagetest.EmptyDSN(t))
	if err := schema.Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for _, table := range bloemTables {
		if !tableExists(t, db, table) {
			t.Errorf("table %s missing after Migrate", table)
		}
	}
	maxVersion, _ := forkVersionRows(t, db)
	if maxVersion != schema.CurrentVersion {
		t.Fatalf("max(version) = %d, want CurrentVersion %d", maxVersion, schema.CurrentVersion)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	db := openRaw(t, storagetest.EmptyDSN(t))
	ctx := context.Background()
	if err := schema.Migrate(ctx, db); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	_, before := forkVersionRows(t, db)
	if err := schema.Migrate(ctx, db); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	_, after := forkVersionRows(t, db)
	if after != before {
		t.Fatalf("second Migrate changed row count: %d -> %d", before, after)
	}
}

func TestMigrateRefusesNewerForkSchema(t *testing.T) {
	db := openRaw(t, storagetest.EmptyDSN(t))
	ctx := context.Background()
	if err := schema.Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO bloem_schema_migrations (version, name, applied_at) VALUES ($1, 'future', now())`,
		schema.CurrentVersion+1); err != nil {
		t.Fatalf("insert future version: %v", err)
	}
	err := schema.Migrate(ctx, db)
	if err == nil {
		t.Fatal("Migrate accepted a newer fork schema")
	}
	if !strings.Contains(err.Error(), "bloem schema version") {
		t.Fatalf("error %q does not mention bloem schema version", err)
	}
}

func TestUpstreamMigrationsUnaffected(t *testing.T) {
	ctx := context.Background()
	database, dsn := storagetest.OpenDSN(t)
	db := database.BloemSQL()
	read := func() (int64, int64) {
		var maxVersion, count int64
		if err := db.QueryRowContext(ctx,
			`SELECT MAX(version), COUNT(*) FROM schema_migrations`).Scan(&maxVersion, &count); err != nil {
			t.Fatalf("read schema_migrations: %v", err)
		}
		return maxVersion, count
	}
	beforeMax, beforeCount := read()
	if err := schema.Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	afterMax, afterCount := read()
	if beforeMax != afterMax || beforeCount != afterCount {
		t.Fatalf("schema_migrations changed: (%d,%d) -> (%d,%d)", beforeMax, beforeCount, afterMax, afterCount)
	}
	reopened, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatalf("second storage.Open: %v", err)
	}
	_ = reopened.Close()
}
