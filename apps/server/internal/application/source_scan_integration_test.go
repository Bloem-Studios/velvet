package application_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestSourceScanHTTPReusesSameScopeAndRejectsConflicts(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	app, err := application.NewWithOptions(ctx, config.Config{
		HTTPAddress: ":8080", ShutdownTimeout: time.Second, DatabaseDriver: "postgres", DatabaseDSN: dsn,
		LogLevel: "error", BootstrapDeviceToken: testAdminDeviceToken, BootstrapDeviceScopes: []string{"catalog:read", "catalog:write"},
	}, buildinfo.Info{Version: "test"}, application.Options{IdentityResolver: adminIdentityResolver{}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	db, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	libraryID := createTestLibrary(t, app, "Admission")
	first := createTestSourceInLibrary(t, app, libraryID, "First", t.TempDir())
	second := createTestSourceInLibrary(t, app, libraryID, "Second", t.TempDir())
	// Persist a queued scan without dispatching its worker, making admission deterministic.
	active, _, err := db.StartSourceScanJob(ctx, libraryID, first)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		sourceID string
		status   int
	}{{first, http.StatusOK}, {second, http.StatusConflict}, {"", http.StatusConflict}} {
		body := `{}`
		if item.sourceID != "" {
			body = fmt.Sprintf(`{"sourceId":%q}`, item.sourceID)
		}
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+libraryID+"/scans", strings.NewReader(body)))
		if response.Code != item.status {
			t.Fatalf("scope %q got %d want %d: %s", item.sourceID, response.Code, item.status, response.Body.String())
		}
		if response.Code == http.StatusOK {
			var reused struct{ ID, SourceID string }
			if json.Unmarshal(response.Body.Bytes(), &reused) != nil || reused.ID != active.ID || reused.SourceID != first {
				t.Fatalf("wrong reused job: %s", response.Body.String())
			}
		} else {
			assertAPIError(t, response, http.StatusConflict, "scan_scope_conflict")
		}
	}
}

func TestSourceScanInventoriesOnlySelectedLocationAndPreservesOtherLocations(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Scoped scans")
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	for _, root := range []string{firstRoot, secondRoot} {
		if err := os.WriteFile(filepath.Join(root, "scene.mp4"), []byte(root), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := createTestSourceInLibrary(t, app, libraryID, "First", firstRoot)
	second := createTestSourceInLibrary(t, app, libraryID, "Second", secondRoot)
	start := func(sourceID string) string {
		t.Helper()
		body := `{}`
		if sourceID != "" {
			body = fmt.Sprintf(`{"sourceId":%q}`, sourceID)
		}
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+libraryID+"/scans", strings.NewReader(body)))
		var job struct{ ID, SourceID string }
		if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &job) != nil || job.SourceID != sourceID {
			t.Fatalf("start scoped scan: %d %s", response.Code, response.Body.String())
		}
		return job.ID
	}
	jobID := start(first)
	completed := waitForScanStatus(t, app, libraryID, jobID, "completed")
	if completed.ObservedFiles != 1 || completed.HashedFiles != 1 {
		t.Fatalf("scanned other source: %#v", completed)
	}
	// A later read must retain the scope, not just the create response.
	history := httptest.NewRecorder()
	app.Handler().ServeHTTP(history, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+libraryID+"/scans/"+jobID, nil))
	var saved struct{ SourceID string }
	if json.Unmarshal(history.Body.Bytes(), &saved) != nil || saved.SourceID != first {
		t.Fatalf("lost scope: %s", history.Body.String())
	}
	unchanged := waitForScanStatus(t, app, libraryID, start(first), "completed")
	if unchanged.HashedFiles != 0 || unchanged.ObservedFiles != 1 {
		t.Fatalf("unchanged source was rehashed: %#v", unchanged)
	}
	waitForScanStatus(t, app, libraryID, start(""), "completed")
	// An offline selected root fails safely without marking its files missing.
	if err := os.Rename(secondRoot, secondRoot+"-offline"); err != nil {
		t.Fatal(err)
	}
	waitForScanStatus(t, app, libraryID, start(second), "failed")
	if err := os.Rename(secondRoot+"-offline", secondRoot); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{firstRoot, secondRoot} {
		if err := os.Remove(filepath.Join(root, "scene.mp4")); err != nil {
			t.Fatal(err)
		}
	}
	waitForScanStatus(t, app, libraryID, start(first), "completed")
	filesResponse := httptest.NewRecorder()
	app.Handler().ServeHTTP(filesResponse, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+libraryID+"/files", nil))
	var files struct {
		Items []struct {
			SourceID  string
			Available bool
		}
	}
	if json.Unmarshal(filesResponse.Body.Bytes(), &files) != nil || len(files.Items) != 2 {
		t.Fatalf("unexpected files: %s", filesResponse.Body.String())
	}
	for _, file := range files.Items {
		if file.SourceID == first && file.Available {
			t.Fatal("selected location was not reconciled")
		}
		if file.SourceID == second && !file.Available {
			t.Fatal("unscanned location was marked missing")
		}
	}
}

func TestSourceScanRejectsInvalidOrDisabledScope(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Scope guards")
	source := createTestSourceInLibrary(t, app, libraryID, "Disabled", t.TempDir())
	otherLibrary := createTestLibrary(t, app, "Other library")
	otherSource := createTestSourceInLibrary(t, app, otherLibrary, "Other source", t.TempDir())
	patch := httptest.NewRecorder()
	app.Handler().ServeHTTP(patch, newAuthenticatedRequest(http.MethodPatch, "/api/v1/libraries/"+libraryID+"/sources/"+source, strings.NewReader(`{"enabled":false}`)))
	if patch.Code != http.StatusOK {
		t.Fatalf("disable source: %d %s", patch.Code, patch.Body.String())
	}
	for _, item := range []struct {
		body   string
		status int
	}{
		{fmt.Sprintf(`{"sourceId":%q}`, source), http.StatusUnprocessableEntity},
		{fmt.Sprintf(`{"sourceId":%q}`, otherSource), http.StatusNotFound},
		{`{"sourceId":"00000000-0000-4000-8000-000000000099"}`, http.StatusNotFound},
		{`{"sourceId":""}`, http.StatusBadRequest},
		{`{"sourceId":null}`, http.StatusBadRequest},
		{`{"sourceId":42}`, http.StatusBadRequest},
		{`{"sourceID":"typo"}`, http.StatusBadRequest},
		{`null`, http.StatusBadRequest},
	} {
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+libraryID+"/scans", strings.NewReader(item.body)))
		if response.Code != item.status {
			t.Errorf("%s: got %d want %d: %s", item.body, response.Code, item.status, response.Body.String())
		}
	}
}
