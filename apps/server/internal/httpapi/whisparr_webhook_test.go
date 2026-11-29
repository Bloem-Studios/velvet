package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestWhisparrWebhookQueuesIdempotentPathScanWithoutReconcilingTheLibrary(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Whisparr webhook"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	root := t.TempDir()
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Scenes", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	mediaPath := filepath.Join(root, "Studio", "New Scene.mp4")
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("new scene bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID,
		SourceID: source.ID, RelativePath: "Existing Scene.mp4", SHA256: "f4e08f2048a4c6c4b20e2b1a66c79955d5b46c6bca94590e19a70b4e0be29b5d",
		Size: 21, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatalf("seed existing location: %v", err)
	}

	scanService := scanner.NewWithOptions(database, scanner.Options{PathMappings: []string{"/downloads=" + root}})
	t.Cleanup(func() { _ = scanService.Close() })
	jobs, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create job service: %v", err)
	}
	jobs.SetPathScanRunner(scanService)
	t.Cleanup(func() { _ = jobs.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken,
			Subject: "whisparr", Scopes: []string{"scan:trigger", "catalog:read"}}},
		Audit:      database,
		Jobs:       jobs,
		JobRecords: database,
	})
	routes := handler.Routes()
	testEvent := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/webhooks/whisparr", map[string]any{
			"eventType": "Test", "instanceName": "whisparr",
		}, http.StatusOK)
	if testEvent["accepted"] != true {
		t.Fatalf("Whisparr connection test was not accepted: %#v", testEvent)
	}
	payload := map[string]any{"eventType": "Download", "path": "/downloads/Studio/New Scene.mp4"}
	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/webhooks/whisparr", payload, http.StatusAccepted)
	jobID := started["id"].(string)
	replayed := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/webhooks/whisparr", payload, http.StatusOK)
	if replayed["id"] != jobID {
		t.Fatalf("duplicate webhook created a second job: %#v", replayed)
	}
	adminHandler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       jobs,
		JobRecords: database,
	})
	adminRoutes := adminHandler.Routes()

	deadline := time.Now().Add(3 * time.Second)
	for {
		job := performJSONRequest(t, adminRoutes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/jobs/"+jobID, nil, http.StatusOK)
		if job["status"] == "succeeded" {
			break
		}
		if job["status"] == "failed" || time.Now().After(deadline) {
			t.Fatalf("path scan did not succeed: %#v", job)
		}
		time.Sleep(10 * time.Millisecond)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatalf("list locations: %v", err)
	}
	available := map[string]bool{}
	for _, location := range locations {
		available[location.RelativePath] = location.Available
	}
	if !available["Studio/New Scene.mp4"] || !available["Existing Scene.mp4"] {
		t.Fatalf("selective scan lost delivered or unrelated inventory: %#v", available)
	}

	outsidePath := filepath.Join(t.TempDir(), "outside.mp4")
	if err := os.WriteFile(outsidePath, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/webhooks/whisparr", map[string]any{
			"eventType": "Download", "movieFile": map[string]any{"path": outsidePath}, "release": map[string]any{"quality": "test"},
		}, http.StatusUnprocessableEntity)
}
