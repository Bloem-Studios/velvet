package application_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestLegacyRowsWithoutPluginStartsAndRejectsUserData covers an upgrade that
// still has Core home-rail rows when the user-data plugin is not installed.
// The server must come up, leave those rows in place, and refuse rail
// operations until a later handoff completes.
func TestLegacyRowsWithoutPluginStartsAndRejectsUserData(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	seedLegacyResume(t, ctx, dsn)

	previous := slog.Default()
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	app, err := application.NewWithOptions(ctx, config.Config{
		HTTPAddress: ":8080", ShutdownTimeout: time.Second, DatabaseDriver: "postgres",
		DatabaseDSN: dsn, LogLevel: "info",
	}, buildinfo.Info{Version: "test"}, application.Options{IdentityResolver: adminIdentityResolver{}})
	if err != nil {
		t.Fatalf("startup with legacy rows and no user-data plugin: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })

	message := "user data is unavailable until the user-data plugin is installed and enabled"
	if count := strings.Count(logs.String(), message); count != 1 {
		t.Fatalf("startup log count=%d, want one %q\n%s", count, message, logs.String())
	}

	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/continue", nil))
	if response.Code != http.StatusServiceUnavailable || apiErrorCode(response.Body.Bytes()) != "user_data_unavailable" {
		t.Fatalf("continue without a completed handoff: %d %s", response.Code, response.Body.String())
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var position int64
	if err := raw.QueryRowContext(ctx, `SELECT position_ms FROM home_rail_resume`).Scan(&position); err != nil || position != 10000 {
		t.Fatalf("legacy resume = %d, %v", position, err)
	}
}

func seedLegacyResume(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	// Replay the handoff migration against rows that existed before it. Later
	// migrations in a dirty worktree are removed too so the prefix check does
	// not hide the handoff.
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`ALTER TABLE catalog_event_outbox DROP COLUMN trace_json`,
		`ALTER TABLE metadata_providers DROP COLUMN hold_until`,
		`DELETE FROM schema_migrations WHERE version>=20261006001000`,
		`DROP TABLE IF EXISTS plugin_sources`,
		`DROP TABLE IF EXISTS home_rail_resume`,
		`CREATE TABLE home_rail_resume (subject TEXT, library_id TEXT, scene_id TEXT, position_ms BIGINT, duration_ms BIGINT, updated_at TEXT)`,
		`INSERT INTO home_rail_resume VALUES ('alice', 'library', 'scene', 10000, 60000, '2026-10-01T00:00:00Z')`,
	} {
		if _, err := raw.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
}

func apiErrorCode(body []byte) string {
	var decoded struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &decoded)
	return decoded.Error.Code
}
