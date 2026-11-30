package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type webhookFixture struct {
	database  *storage.Database
	library   storage.Library
	root      string
	mediaPath string
	routes    http.Handler
	admin     http.Handler
}

// newWebhookFixture serves a library whose source root the sender sees as /downloads.
func newWebhookFixture(t *testing.T) webhookFixture {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Library change webhook"})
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
	writeWebhookFile(t, mediaPath, "new scene bytes")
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
	automation := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken,
			Subject: "automation", Scopes: []string{"scan:trigger", "catalog:read"}}},
		Audit: database, Jobs: jobs, JobRecords: database,
	})
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "admin", Roles: []string{"admin"}}},
		Audit: database, Jobs: jobs, JobRecords: database,
	})
	return webhookFixture{database: database, library: library, root: root, mediaPath: mediaPath,
		routes: automation.Routes(), admin: admin.Routes()}
}

func writeWebhookFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture webhookFixture) url(suffix string) string {
	return "/api/v1/libraries/" + fixture.library.ID + "/webhooks/" + suffix
}

func (fixture webhookFixture) waitForJob(t *testing.T, jobID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		job := performJSONRequest(t, fixture.admin, http.MethodGet,
			"/api/v1/libraries/"+fixture.library.ID+"/jobs/"+jobID, nil, http.StatusOK)
		if job["status"] == "succeeded" {
			return
		}
		if job["status"] == "failed" || time.Now().After(deadline) {
			t.Fatalf("path scan did not succeed: %#v", job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func webhookJobIDs(t *testing.T, result map[string]any) []string {
	t.Helper()
	jobs, ok := result["jobs"].([]any)
	if !ok {
		t.Fatalf("webhook result has no jobs: %#v", result)
	}
	ids := make([]string, len(jobs))
	for index, job := range jobs {
		ids[index] = job.(map[string]any)["id"].(string)
	}
	return ids
}

func TestLibraryChangeWebhookQueuesIdempotentPathScansWithoutReconcilingTheLibrary(t *testing.T) {
	fixture := newWebhookFixture(t)
	url := fixture.url("library-change")
	tested := performJSONRequest(t, fixture.routes, http.MethodPost, url,
		map[string]any{"event": "test", "paths": []string{"/downloads/Studio/New Scene.mp4"}}, http.StatusOK)
	if tested["accepted"] != true || tested["event"] != "test" || len(webhookJobIDs(t, tested)) != 0 {
		t.Fatalf("connection test was not accepted without scanning: %#v", tested)
	}
	payload := map[string]any{"event": "added", "paths": []string{"/downloads/Studio/New Scene.mp4"}}
	started := performJSONRequest(t, fixture.routes, http.MethodPost, url, payload, http.StatusAccepted)
	ids := webhookJobIDs(t, started)
	if len(ids) != 1 {
		t.Fatalf("expected one job: %#v", started)
	}
	replayed := performJSONRequest(t, fixture.routes, http.MethodPost, url, payload, http.StatusOK)
	if got := webhookJobIDs(t, replayed); len(got) != 1 || got[0] != ids[0] {
		t.Fatalf("duplicate webhook created a second job: %#v", replayed)
	}
	fixture.waitForJob(t, ids[0])
	locations, err := fixture.database.ListFileLocations(context.Background(), fixture.library.ID)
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

	deleted := performJSONRequest(t, fixture.routes, http.MethodPost, url,
		map[string]any{"event": "deleted", "paths": []string{"/downloads/Studio/Gone.mp4"}}, http.StatusOK)
	if deleted["skippedPaths"] != float64(1) || len(webhookJobIDs(t, deleted)) != 0 {
		t.Fatalf("a missing deleted path was not skipped: %#v", deleted)
	}
	outsidePath := filepath.Join(t.TempDir(), "outside.mp4")
	writeWebhookFile(t, outsidePath, "outside")
	performJSONRequest(t, fixture.routes, http.MethodPost, url,
		map[string]any{"event": "added", "paths": []string{outsidePath}}, http.StatusUnprocessableEntity)
	for name, body := range map[string]any{
		"unknown event": map[string]any{"event": "grabbed", "paths": []string{"/downloads/Studio/New Scene.mp4"}},
		"unknown field": map[string]any{"event": "added", "path": "/downloads/Studio/New Scene.mp4"},
		"blank path":    map[string]any{"event": "added", "paths": []string{" "}},
		"long key":      map[string]any{"event": "added", "paths": []string{"/downloads/a.mp4"}, "idempotencyKey": strings.Repeat("k", 97)},
	} {
		t.Run(name, func(t *testing.T) {
			performJSONRequest(t, fixture.routes, http.MethodPost, url, body, http.StatusBadRequest)
		})
	}
	missing := performJSONRequest(t, fixture.routes, http.MethodPost, url, map[string]any{"event": "added"}, http.StatusBadRequest)
	if !strings.Contains(jsonString(t, missing), "missing_webhook_path") {
		t.Fatalf("expected missing_webhook_path: %#v", missing)
	}
	performJSONRequest(t, fixture.routes, http.MethodPost, url+"?format=other", payload, http.StatusBadRequest)
}

func TestLibraryChangeWebhookKeysEachPathOfAKeyedDelivery(t *testing.T) {
	fixture := newWebhookFixture(t)
	writeWebhookFile(t, filepath.Join(fixture.root, "Studio", "Second.mp4"), "second scene bytes")
	payload := map[string]any{"event": "renamed", "idempotencyKey": "delivery-1",
		"paths": []string{"/downloads/Studio/New Scene.mp4", "/downloads/Studio/Second.mp4", "/downloads/Studio/Second.mp4"}}
	started := performJSONRequest(t, fixture.routes, http.MethodPost, fixture.url("library-change"), payload, http.StatusAccepted)
	ids := webhookJobIDs(t, started)
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("expected one job per distinct path: %#v", started)
	}
	replayed := performJSONRequest(t, fixture.routes, http.MethodPost, fixture.url("library-change"), payload, http.StatusOK)
	if got := webhookJobIDs(t, replayed); len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("keyed replay queued new jobs: %#v", replayed)
	}
}

func TestLibraryChangeWebhookKeepsLongKeysIdempotentForEveryPath(t *testing.T) {
	fixture := newWebhookFixture(t)
	second := filepath.Join(fixture.root, "Studio", "Second.mp4")
	writeWebhookFile(t, second, "second scene bytes")
	payload := map[string]any{"event": "added", "idempotencyKey": strings.Repeat("k", 96),
		"paths": []string{"/downloads/Studio/New Scene.mp4", "/downloads/Studio/Second.mp4"}}
	started := performJSONRequest(t, fixture.routes, http.MethodPost, fixture.url("library-change"), payload, http.StatusAccepted)
	ids := webhookJobIDs(t, started)
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("expected one job per path: %#v", started)
	}
	// A changed file must not turn the replay into a new delivery.
	writeWebhookFile(t, second, "second scene bytes, rewritten")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(second, future, future); err != nil {
		t.Fatal(err)
	}
	replayed := performJSONRequest(t, fixture.routes, http.MethodPost, fixture.url("library-change"), payload, http.StatusOK)
	if got := webhookJobIDs(t, replayed); len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("long-key replay queued new jobs: %#v want %v", replayed, ids)
	}
}

func TestLibraryChangeWebhookAdaptsArrBodies(t *testing.T) {
	fixture := newWebhookFixture(t)
	writeWebhookFile(t, filepath.Join(fixture.root, "Show", "S01E01.mkv"), "episode one")
	writeWebhookFile(t, filepath.Join(fixture.root, "Show", "S01E02.mkv"), "episode two")
	url := fixture.url("library-change") + "?format=arr"
	tested := performJSONRequest(t, fixture.routes, http.MethodPost, url,
		map[string]any{"eventType": "Test", "instanceName": "sender"}, http.StatusOK)
	if tested["event"] != "test" {
		t.Fatalf("arr connection test was not accepted: %#v", tested)
	}
	started := performJSONRequest(t, fixture.routes, http.MethodPost, url, map[string]any{
		"eventType": "Download", "isUpgrade": true, "series": map[string]any{"path": "/downloads/Show"},
		"episodeFiles": []any{map[string]any{"path": "/downloads/Show/S01E01.mkv"}, map[string]any{"path": "/downloads/Show/S01E02.mkv"}},
		"deletedFiles": []any{map[string]any{"path": "/downloads/Show/old.mkv"}},
	}, http.StatusAccepted)
	if started["event"] != "upgraded" || len(webhookJobIDs(t, started)) != 2 {
		t.Fatalf("arr upgrade did not queue each file: %#v", started)
	}
	folder := performJSONRequest(t, fixture.routes, http.MethodPost, url, map[string]any{
		"eventType": "Rename", "movie": map[string]any{"folderPath": "/downloads/Studio"},
	}, http.StatusAccepted)
	if folder["event"] != "renamed" || len(webhookJobIDs(t, folder)) != 1 {
		t.Fatalf("arr rename did not fall back to the folder: %#v", folder)
	}
	deleted := performJSONRequest(t, fixture.routes, http.MethodPost, url, map[string]any{
		"eventType": "MovieFileDelete", "movieFile": map[string]any{"path": "/downloads/Studio/Gone.mp4"},
	}, http.StatusOK)
	if deleted["event"] != "deleted" || deleted["skippedPaths"] != float64(1) {
		t.Fatalf("arr delete was not skipped: %#v", deleted)
	}
	performJSONRequest(t, fixture.routes, http.MethodPost, url, map[string]any{"eventType": "Grab"}, http.StatusBadRequest)
}

func TestDeprecatedArrWebhookRouteKeepsItsSingleJobResponse(t *testing.T) {
	fixture := newWebhookFixture(t)
	alias := fixture.url("whisparr")
	tested := performJSONRequest(t, fixture.routes, http.MethodPost, alias,
		map[string]any{"eventType": "Test", "instanceName": "sender"}, http.StatusOK)
	if tested["accepted"] != true || tested["eventType"] != "Test" {
		t.Fatalf("alias connection test changed: %#v", tested)
	}
	payload := map[string]any{"eventType": "Download", "path": "/downloads/Studio/New Scene.mp4",
		"movieFile": map[string]any{"path": "/downloads/Studio/Other.mp4"}}
	started := performJSONRequest(t, fixture.routes, http.MethodPost, alias, payload, http.StatusAccepted)
	jobID, _ := started["id"].(string)
	if jobID == "" || started["type"] != "path_scan" {
		t.Fatalf("alias did not answer with one job: %#v", started)
	}
	replayed := performJSONRequest(t, fixture.routes, http.MethodPost, alias, payload, http.StatusOK)
	if replayed["id"] != jobID {
		t.Fatalf("duplicate alias delivery created a second job: %#v", replayed)
	}
	generic := performJSONRequest(t, fixture.routes, http.MethodPost, fixture.url("library-change")+"?format=arr",
		map[string]any{"eventType": "Download", "path": "/downloads/Studio/New Scene.mp4"}, http.StatusOK)
	if ids := webhookJobIDs(t, generic); len(ids) != 1 || ids[0] != jobID {
		t.Fatalf("alias and generic route keyed the same delivery differently: %#v", generic)
	}
	fixture.waitForJob(t, jobID)
	outsidePath := filepath.Join(t.TempDir(), "outside.mp4")
	writeWebhookFile(t, outsidePath, "outside")
	performJSONRequest(t, fixture.routes, http.MethodPost, alias, map[string]any{
		"eventType": "Download", "movieFile": map[string]any{"path": outsidePath}, "release": map[string]any{"quality": "test"},
	}, http.StatusUnprocessableEntity)
	performJSONRequest(t, fixture.routes, http.MethodPost, alias, map[string]any{
		"eventType": "MovieFileDelete", "movieFile": map[string]any{"path": "/downloads/Studio/Gone.mp4"},
	}, http.StatusUnprocessableEntity)
}

func TestLibraryChangeWebhookReusesJobsStoredUnderTheOldKeyPrefix(t *testing.T) {
	fixture := newWebhookFixture(t)
	resolved, err := filepath.EvalSymlinks(fixture.mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"path": resolved})
	stored, _, err := fixture.database.CreateJob(context.Background(), storage.CreateJobParams{LibraryID: fixture.library.ID,
		Type: storage.JobTypePathScan, IdempotencyKey: "whisparr:delivery-7", MaxAttempts: 3,
		ProgressTotal: 1, ProgressUnit: "path", RequestJSON: request})
	if err != nil {
		t.Fatalf("seed old job: %v", err)
	}
	body := strings.NewReader(`{"event":"added","paths":["/downloads/Studio/New Scene.mp4"]}`)
	httpRequest := httptest.NewRequest(http.MethodPost, fixture.url("library-change"), body)
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("X-Webhook-ID", "delivery-7")
	response := httptest.NewRecorder()
	fixture.routes.ServeHTTP(response, httpRequest)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), stored.ID) {
		t.Fatalf("old keyed delivery was not reused: %d %s", response.Code, response.Body.String())
	}
}

func TestLibraryChangeWebhookKeepsLongHeaderIDsIdempotent(t *testing.T) {
	fixture := newWebhookFixture(t)
	second := filepath.Join(fixture.root, "Studio", "Second.mp4")
	writeWebhookFile(t, second, "second scene bytes")
	deliver := func(status int) []string {
		body := strings.NewReader(`{"event":"added","paths":["/downloads/Studio/New Scene.mp4","/downloads/Studio/Second.mp4"]}`)
		request := httptest.NewRequest(http.MethodPost, fixture.url("library-change"), body)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Webhook-ID", strings.Repeat("h", 120))
		response := httptest.NewRecorder()
		fixture.routes.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("delivery: %d %s", response.Code, response.Body.String())
		}
		var decoded map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		return webhookJobIDs(t, decoded)
	}
	ids := deliver(http.StatusAccepted)
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("expected one job per path: %v", ids)
	}
	// Both files change, so only the delivery key can match the replay.
	for _, path := range []string{filepath.Join(fixture.root, "Studio", "New Scene.mp4"), second} {
		writeWebhookFile(t, path, "rewritten")
		future := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, future, future); err != nil {
			t.Fatal(err)
		}
	}
	if got := deliver(http.StatusOK); len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("long-header replay queued new jobs: %v want %v", got, ids)
	}
}
