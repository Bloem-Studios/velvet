package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// One PATCH gives a source Velvet disabled for its
// locator an absolute locator and enables it: 200, the reason cleared, its
// waiting work queued again, and the inspector told.
func TestEnablingAnUnresolvedSourceWithAnAbsoluteLocatorReopensItsWork(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "failed.mp4", SHA256: strings.Repeat("ab", 32), Size: 10, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	// Saved relative by an earlier version, its inspection failed for it.
	for _, statement := range []string{
		`UPDATE library_sources SET locator = 'legacy/media', locator_hash = 'legacy' WHERE id = '` + source.ID + `'`,
		`UPDATE media_inspections SET status = 'failed', attempt_count = 3, error_code = 'invalid_location'`,
	} {
		if _, err := raw.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.DisableUnresolvedSources(ctx); err != nil {
		t.Fatal(err)
	}
	notified := 0
	handler := NewTestHandler(t, Dependencies{LibrarySources: database, InspectionNotifier: func() { notified++ }})
	absolute := t.TempDir()
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/library-sources/"+source.ID,
		strings.NewReader(fmt.Sprintf(`{"locator":%q,"enabled":true}`, absolute)))
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", source.ID)
	response := httptest.NewRecorder()
	handler.updateLibrarySource(response, request)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "disabledReason") ||
		!strings.Contains(response.Body.String(), `"enabled":true`) {
		t.Fatalf("enable = %d %s; want 200, enabled, no disabled reason", response.Code, response.Body.String())
	}
	enabled, err := database.GetLibrarySource(ctx, source.ID)
	if err != nil || !enabled.Enabled || enabled.DisabledReason != "" || enabled.Locator != absolute {
		t.Fatalf("source = %+v, %v; want it enabled at its absolute locator", enabled, err)
	}
	var status string
	var attempts int
	if err := raw.QueryRowContext(ctx, `SELECT status, attempt_count FROM media_inspections`).Scan(&status,
		&attempts); err != nil || status != "pending" || attempts != 0 {
		t.Fatalf("its inspection = %s with %d attempts, %v; want it queued again", status, attempts, err)
	}
	if notified != 1 {
		t.Fatalf("inspector told %d times; want once", notified)
	}
}
