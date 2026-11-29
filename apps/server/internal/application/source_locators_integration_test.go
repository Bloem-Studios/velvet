package application_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A filesystem source saved with a
// relative locator is made absolute at startup against
// VELVET_LEGACY_SOURCE_BASE, never against the working directory, and is left
// as it is (and still updatable) without it.
func TestARelativeSourceLocatorIsMadeAbsoluteAtStartup(t *testing.T) {
	for _, withBase := range []bool{false, true} {
		t.Run(map[bool]string{false: "without a base", true: "with a base"}[withBase], func(t *testing.T) {
			relativeLocatorAtStartup(t, withBase)
		})
	}
}

func relativeLocatorAtStartup(t *testing.T, withBase bool) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: "/media/placeholder", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = database.Close()
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `UPDATE library_sources SET locator = 'legacy/media' WHERE id = $1`,
		source.ID); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	t.Chdir(t.TempDir())
	base := ""
	if withBase {
		base = t.TempDir()
	}
	app, err := application.NewWithOptions(ctx, config.Config{
		HTTPAddress: ":8080", ShutdownTimeout: time.Second, DatabaseDriver: "postgres", DatabaseDSN: dsn,
		LogLevel: "info", BootstrapDeviceToken: testAdminDeviceToken, LegacySourceBase: base,
		BootstrapDeviceScopes: []string{"catalog:read", "catalog:write"},
	}, buildinfo.Info{Version: "test"}, application.Options{IdentityResolver: adminIdentityResolver{}})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })

	read := httptest.NewRecorder()
	app.Handler().ServeHTTP(read, newAuthenticatedRequest(http.MethodGet, "/api/v1/library-sources/"+source.ID, nil))
	var body struct {
		Locator        string `json:"locator"`
		Enabled        bool   `json:"enabled"`
		DisabledReason string `json:"disabledReason"`
	}
	if err := json.NewDecoder(read.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	want := "legacy/media"
	if withBase {
		want = filepath.Join(base, "legacy", "media")
	}
	if body.Locator != want {
		t.Fatalf("locator after startup = %q; want %q", body.Locator, want)
	}
	// Without a base the source is disabled, and
	// says why; converted, it is enabled again.
	if withBase != body.Enabled || (!withBase && body.DisabledReason != "unresolved_locator") {
		t.Fatalf("source after startup = enabled %v, reason %q", body.Enabled, body.DisabledReason)
	}
	update := httptest.NewRecorder()
	app.Handler().ServeHTTP(update, newAuthenticatedRequest(http.MethodPatch, "/api/v1/library-sources/"+source.ID,
		strings.NewReader(`{"name":"Legacy renamed"}`)))
	if update.Code != http.StatusOK {
		t.Fatalf("update after startup = %d %s", update.Code, update.Body.String())
	}
}
