package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

type studioFingerprintScene struct {
	sceneID, blobID, renditionID string
}

// createStudioFingerprintCatalog is one studio whose scenes each hold one
// video without a pHash, keyed by name.
func createStudioFingerprintCatalog(t *testing.T, names ...string) (*storage.Database, storage.Library,
	storage.CatalogEntity, map[string]studioFingerprintScene) {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open studio fingerprint database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Studio fingerprints"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityStudio, Name: "Studio"})
	if err != nil {
		t.Fatalf("create studio: %v", err)
	}
	scenes := map[string]studioFingerprintScene{}
	for index, name := range names {
		now := time.Now().UTC()
		digest := strings.Repeat(string(rune('a'+index)), 64)
		if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: name + ".mp4", SHA256: digest, Size: 42, ModifiedAt: now, ObservedAt: now}}); err != nil {
			t.Fatalf("observe %s: %v", name, err)
		}
		locations, err := database.ListFileLocations(ctx, library.ID)
		if err != nil {
			t.Fatalf("list locations: %v", err)
		}
		blobID := ""
		for _, location := range locations {
			if location.RelativePath == name+".mp4" {
				blobID = location.BlobID
			}
		}
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: name, Editions: []storage.CreateEditionParams{{Name: "Original",
				Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
					StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
					Renditions: []storage.CreateRenditionParams{{BlobID: blobID, Label: "Original",
						Container: "mp4", VideoCodec: "h264", Width: 1280, Height: 720, DurationMS: 60_000}},
				}}}},
		})
		if err != nil {
			t.Fatalf("create %s scene: %v", name, err)
		}
		if err := database.SetSceneCatalogEntities(ctx, graph.Scene.ID, storage.CatalogEntityStudio,
			[]string{studio.ID}); err != nil {
			t.Fatalf("link %s to the studio: %v", name, err)
		}
		scenes[name] = studioFingerprintScene{sceneID: graph.Scene.ID, blobID: blobID,
			renditionID: graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID}
	}
	return database, library, studio, scenes
}

// backgroundPHash queues a scene's pHash as the background walk does.
func backgroundPHash(t *testing.T, database *storage.Database, libraryID string, scene studioFingerprintScene) storage.GeneratedAsset {
	t.Helper()
	asset, _, _, err := database.RequestSeekAsset(context.Background(), libraryID, scene.blobID,
		"stash-compatible-video-phash-"+scene.blobID, storage.SeekAssetParameters{RenditionID: scene.renditionID,
			Kind: storage.SeekAssetFingerprint, IntervalMS: storage.FingerprintIntervalMS(60_000)})
	if err != nil {
		t.Fatalf("queue background pHash: %v", err)
	}
	return asset
}

func activeGeneratedAssetJobs(t *testing.T, database *storage.Database, libraryID string) int {
	t.Helper()
	jobs, err := database.ListJobs(context.Background(), storage.ListJobsParams{LibraryID: libraryID,
		Type: storage.JobTypeGeneratedAsset, Limit: 100})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	active := 0
	for _, job := range jobs {
		if job.Status == storage.JobQueued || job.Status == storage.JobRunning {
			active++
		}
	}
	return active
}

// Forcing a studio's missing fingerprints moves the background backlog's
// queued pHash work to the front instead of calling it already queued,
// queues the missing one, and counts what it leaves alone. A
// second request queues nothing again.
func TestForceStudioFingerprintsPromotesQueuedWorkAndCountsEachState(t *testing.T) {
	ctx := context.Background()
	database, library, studio, scenes := createStudioFingerprintCatalog(t, "missing", "queued", "running", "damaged")
	queued := backgroundPHash(t, database, library.ID, scenes["queued"])
	running := backgroundPHash(t, database, library.ID, scenes["running"])
	if _, err := database.ClaimGeneratedAsset(ctx, running.ID, running.JobID); err != nil {
		t.Fatalf("claim running pHash: %v", err)
	}
	damaged := backgroundPHash(t, database, library.ID, scenes["damaged"])
	if _, err := database.ClaimGeneratedAsset(ctx, damaged.ID, damaged.JobID); err != nil {
		t.Fatalf("claim damaged pHash: %v", err)
	}
	if err := database.StartGeneratedAssetAttempt(ctx, damaged.ID, damaged.JobID, "software", "software:default"); err != nil {
		t.Fatalf("start damaged attempt: %v", err)
	}
	if err := database.FailGeneratedAsset(ctx, damaged.ID, damaged.JobID, "media_damaged", "The file is damaged."); err != nil {
		t.Fatalf("fail damaged pHash: %v", err)
	}

	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create job service: %v", err)
	}
	// Requested work waits in the runner, so it is still queued or running
	// when the request is repeated.
	runner := fingerprintRefreshRunner{instantGeneratedAssetRunner: instantGeneratedAssetRunner{database: database},
		started: make(chan string, 20), release: make(chan struct{})}
	service.SetGeneratedAssetRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: database, Scenes: database, Metadata: database, Jobs: service, JobRecords: database,
	})
	target := "/api/v1/libraries/" + library.ID + "/studios/" + studio.ID + "/fingerprints"

	first := performJSONRequest(t, handler.Routes(), http.MethodPost, target, nil, http.StatusAccepted)
	want := map[string]float64{"targetCount": 2, "queued": 1, "promoted": 1, "alreadyQueued": 0, "running": 1,
		"ready": 0, "failed": 1, "damaged": 1, "unavailable": 0}
	for field, value := range want {
		if first[field] != value {
			encoded, _ := json.Marshal(first)
			t.Fatalf("first request %s = %v, want %v: %s", field, first[field], value, encoded)
		}
	}
	promoted, err := database.GetGeneratedAsset(ctx, library.ID, queued.ID)
	if err != nil {
		t.Fatalf("read promoted asset: %v", err)
	}
	if promoted.JobID == queued.JobID {
		t.Fatalf("the queued pHash still waits on its background job %s", queued.JobID)
	}
	background, err := database.GetJob(ctx, library.ID, queued.JobID)
	if err != nil || background.Status != storage.JobCancelled {
		t.Fatalf("background job after promotion = %#v, %v; want it replaced", background, err)
	}
	jobsAfterFirst := activeGeneratedAssetJobs(t, database, library.ID)

	second := performJSONRequest(t, handler.Routes(), http.MethodPost, target, nil, http.StatusAccepted)
	if second["queued"] != float64(0) || second["promoted"] != float64(0) {
		encoded, _ := json.Marshal(second)
		t.Fatalf("a repeated request queued work again: %s", encoded)
	}
	// What the first request queued is now waiting or running at a person's
	// priority; the background job that was running still is.
	if total := second["alreadyQueued"].(float64) + second["running"].(float64); total != 3 ||
		second["failed"] != float64(1) || second["damaged"] != float64(1) {
		encoded, _ := json.Marshal(second)
		t.Fatalf("second request counts: %s", encoded)
	}
	if jobs := activeGeneratedAssetJobs(t, database, library.ID); jobs != jobsAfterFirst {
		t.Fatalf("active generated asset jobs = %d after the second request, want %d", jobs, jobsAfterFirst)
	}
}

// A performer's "Force missing fingerprints" has the studio's
// counts and promotion, over the scenes the performer is in.
func TestForcePerformerFingerprintsPromotesQueuedWorkAndCountsEachState(t *testing.T) {
	ctx := context.Background()
	database, library, _, scenes := createStudioFingerprintCatalog(t, "missing", "queued", "running", "elsewhere")
	performer, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Performer"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"missing", "queued", "running"} {
		if err := database.SetSceneCatalogEntities(ctx, scenes[name].sceneID, storage.CatalogEntityPerformer,
			[]string{performer.ID}); err != nil {
			t.Fatal(err)
		}
	}
	queued := backgroundPHash(t, database, library.ID, scenes["queued"])
	running := backgroundPHash(t, database, library.ID, scenes["running"])
	if _, err := database.ClaimGeneratedAsset(ctx, running.ID, running.JobID); err != nil {
		t.Fatal(err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	runner := fingerprintRefreshRunner{instantGeneratedAssetRunner: instantGeneratedAssetRunner{database: database},
		started: make(chan string, 20), release: make(chan struct{})}
	service.SetGeneratedAssetRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: database, Scenes: database, Metadata: database, Jobs: service, JobRecords: database,
	}).Routes()
	target := "/api/v1/libraries/" + library.ID + "/performers/" + performer.ID + "/fingerprints"

	first := performJSONRequest(t, routes, http.MethodPost, target, nil, http.StatusAccepted)
	for field, value := range map[string]any{"performerId": performer.ID, "targetCount": float64(2),
		"queued": float64(1), "promoted": float64(1), "running": float64(1), "failed": float64(0)} {
		if first[field] != value {
			encoded, _ := json.Marshal(first)
			t.Fatalf("performer request %s = %v, want %v: %s", field, first[field], value, encoded)
		}
	}
	if promoted, err := database.GetGeneratedAsset(ctx, library.ID, queued.ID); err != nil || promoted.JobID == queued.JobID {
		t.Fatalf("the performer's queued pHash was not moved to the front: %#v, %v", promoted, err)
	}
	jobsAfterFirst := activeGeneratedAssetJobs(t, database, library.ID)
	second := performJSONRequest(t, routes, http.MethodPost, target, nil, http.StatusAccepted)
	if second["queued"] != float64(0) || second["promoted"] != float64(0) ||
		activeGeneratedAssetJobs(t, database, library.ID) != jobsAfterFirst {
		encoded, _ := json.Marshal(second)
		t.Fatalf("a repeated performer request queued work again: %s", encoded)
	}
}

type recordingEntityRefreshes struct {
	requests []metadataservice.StudioRefreshRequest
}

func (refreshes *recordingEntityRefreshes) Force(_ context.Context,
	request metadataservice.StudioRefreshRequest) (metadataservice.StudioRefreshResult, error) {
	refreshes.requests = append(refreshes.requests, request)
	return metadataservice.StudioRefreshResult{ProviderCount: 2, EntityCount: 4, Queued: 8}, nil
}

// A performer's "Refresh metadata" forces the performer and their
// scenes as a studio's does, for the same people.
func TestForcePerformerMetadataRefreshAndItsPermissions(t *testing.T) {
	performerID := "00000000-0000-4000-8000-00000000f001"
	libraryID := "00000000-0000-4000-8000-000000000001"
	refreshes := &recordingEntityRefreshes{}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: acceptingAuditStore{}, StudioRefreshes: refreshes,
	}).Routes()
	result := performJSONRequest(t, admin, http.MethodPost,
		"/api/v1/libraries/"+libraryID+"/performers/"+performerID+"/metadata/refreshes", nil, http.StatusAccepted)
	if result["performerId"] != performerID || result["queued"] != float64(8) || len(refreshes.requests) != 1 ||
		refreshes.requests[0].Kind != storage.CatalogEntityPerformer || refreshes.requests[0].StudioID != performerID ||
		refreshes.requests[0].Actor != "metadata-admin" {
		t.Fatalf("performer refresh = %#v, requests %#v", result, refreshes.requests)
	}

	user := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-user", Roles: []string{"user"},
		}},
		Audit: acceptingAuditStore{}, StudioRefreshes: refreshes,
	}).Routes()
	for _, path := range []string{"/metadata/refreshes", "/fingerprints"} {
		denied := httptest.NewRecorder()
		user.ServeHTTP(denied, httptest.NewRequest(http.MethodPost,
			"/api/v1/libraries/"+libraryID+"/performers/"+performerID+path, nil))
		if denied.Code != http.StatusForbidden {
			t.Fatalf("an ordinary user reached %s: %d %s", path, denied.Code, denied.Body.String())
		}
	}
	if len(refreshes.requests) != 1 {
		t.Fatalf("a denied request was forwarded: %#v", refreshes.requests)
	}
}
