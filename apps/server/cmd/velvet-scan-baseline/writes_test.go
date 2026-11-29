package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/fingerprint"
)

func TestWriteCounterCountsRowsAndWriteTransactionsOnlyForTheTargetDSN(t *testing.T) {
	dsn := storagetest.EmptyDSN(t)
	counter := newWriteCounter()
	name, unregister, err := countingPostgresDSN(dsn, counter)
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	db, err := sql.Open("pgx", name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TABLE items (id BIGSERIAL PRIMARY KEY, name TEXT)`,
		`INSERT INTO items (name) VALUES ('a'), ('b'), ('c')`,
		`UPDATE items SET name='z' WHERE id=1`,
		`SELECT COUNT(*) FROM items`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	got := counter.snapshot()
	if got.Rows["items insert"] != 3 || got.Rows["items update"] != 1 || got.Rows["items delete"] != 1 {
		t.Fatalf("rows = %v", got.Rows)
	}
	// CREATE TABLE writes no tracked rows and the rollback commits nothing:
	// only the INSERT and UPDATE autocommits are write transactions.
	if got.Txns != 2 {
		t.Fatalf("transactions = %d, want 2", got.Txns)
	}

	other, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.ExecContext(ctx, `INSERT INTO items (name) VALUES ('uncounted')`); err != nil {
		t.Fatal(err)
	}
	if after := counter.snapshot(); after.Rows["items insert"] != 3 {
		t.Fatalf("a connection with another DSN was counted: %v", after.Rows)
	}
}

func TestWriteSnapshotWindow(t *testing.T) {
	earlier := writeSnapshot{Rows: map[string]int64{"a insert": 2, "b update": 5}, Txns: 3}
	later := writeSnapshot{Rows: map[string]int64{"a insert": 2, "b update": 9, "c delete": 1}, Txns: 7}
	window := later.minus(earlier)
	if window.totalRows() != 5 || window.Txns != 4 || len(window.Rows) != 2 {
		t.Fatalf("window = %+v", window)
	}
	if top := window.topTables(1); len(top) != 1 || top[0].Key != "b update" {
		t.Fatalf("top = %+v", top)
	}
}

func TestWriteTableNamesTheTargetTable(t *testing.T) {
	cases := map[string]string{
		`INSERT INTO file_locations (id) VALUES ($1) ON CONFLICT (id) DO UPDATE SET id=excluded.id`: "file_locations",
		`UPDATE scan_jobs SET status=$1 WHERE id=$2`:                                                "scan_jobs",
		`  delete from "catalog_event_outbox" where id = $1`:                                        "catalog_event_outbox",
		`WITH picked AS (SELECT id FROM jobs) UPDATE operational_jobs SET status='queued'`:          "operational_jobs",
		`UPDATE public.media_blobs SET size_bytes=1`:                                                "media_blobs",
		`SELECT 1`: "unknown",
	}
	for statement, want := range cases {
		if got := writeTable(statement); got != want {
			t.Errorf("writeTable(%q) = %q, want %q", statement, got, want)
		}
	}
}

func TestBytePassReplayMatchesComputeCheap(t *testing.T) {
	payload := bytes.Repeat([]byte("velvet-fixture-"), 20_000) // 300,000 bytes
	path := filepath.Join(t.TempDir(), "fixture.mp4")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	replay, hashes, err := replayBytePass(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := fingerprint.ComputeCheap(context.Background(), bytes.NewReader(payload), int64(len(payload)), false)
	if err != nil {
		t.Fatal(err)
	}
	if hashes != direct {
		t.Fatalf("replay hashes %+v differ from ComputeCheap %+v", hashes, direct)
	}
	// The pass reads each byte once; OSHash uses the head and tail it saw.
	if want := int64(len(payload)); replay.Bytes != want || replay.Size != int64(len(payload)) {
		t.Fatalf("replay read %d of %d bytes, want %d", replay.Bytes, replay.Size, want)
	}
}

func TestObserverBindNumbersPostgresPlaceholders(t *testing.T) {
	if got := (&observer{}).bind(`a=? AND b=?`); got != `a=$1 AND b=$2` {
		t.Fatalf("bind = %q", got)
	}
}

// The server reaches its database through the pgx
// configuration countingPostgresDSN registers, whose name is no PostgreSQL
// connection string. The real DSN is what startup validates.
func TestTheServerConfigurationAcceptsTheTracedConnection(t *testing.T) {
	configuration, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	configuration.RuntimeRoot, configuration.PlaybackRuntimeRoot = t.TempDir(), t.TempDir()
	dsn := "postgres://velvet:secret@127.0.0.1:5432/velvet_scan_baseline_1?sslmode=disable"
	traced, unregister, err := countingPostgresDSN(dsn, newWriteCounter())
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	if err := useTracedDatabase(&configuration, dsn, traced); err != nil {
		t.Fatalf("server configuration refused the traced connection: %v", err)
	}
	if configuration.DatabaseDSN != traced {
		t.Fatalf("server DSN = %q, want the traced connection %q", configuration.DatabaseDSN, traced)
	}
	if err := useTracedDatabase(&configuration, "/tmp/velvet.db", traced); err == nil {
		t.Fatal("an invalid database DSN was accepted behind the traced connection")
	}
}
