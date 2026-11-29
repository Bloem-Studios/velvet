package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestSceneBrowseExposesOnlyReadyGeneratedPreviewThroughPublicSeam(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "preview-admin", Roles: []string{"admin"}}},
		Audit:              database,
		Jobs:               service,
		JobRecords:         database,
		Scenes:             database,
		Catalog:            catalogread.New(database),
		ImageGalleries:     database,
		GeneratedAssetRoot: t.TempDir(),
	})
	routes := handler.Routes()
	browseURL := "/api/v1/libraries/" + library.ID + "/scenes?limit=10"
	browse := performJSONRequest(t, routes, http.MethodGet, browseURL, nil, http.StatusOK)
	item := browse["items"].([]any)[0].(map[string]any)
	if item["previewState"] != "missing" || item["previewUrl"] != "" {
		t.Fatalf("scene without a generated preview must expose missing availability and no URL: %#v", item)
	}
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/seek",
		map[string]any{"blobId": rendition["blob"].(map[string]any)["id"], "renditionId": rendition["id"], "type": "preview",
			"idempotencyKey": "browse-preview", "width": 320, "height": 180, "startMs": 0, "durationMs": 2000}, http.StatusAccepted)
	assetID := started["asset"].(map[string]any)["id"].(string)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		browse = performJSONRequest(t, routes, http.MethodGet, browseURL, nil, http.StatusOK)
		item = browse["items"].([]any)[0].(map[string]any)
		if item["previewState"] == "ready" {
			break
		}
		if item["previewUrl"] != "" {
			t.Fatalf("unfinished preview exposed a media URL: %#v", item)
		}
		time.Sleep(5 * time.Millisecond)
	}
	wantURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + assetID + "/content"
	if item["previewState"] != "ready" || item["previewUrl"] != wantURL {
		t.Fatalf("ready preview was not exposed through authorized generated content: %#v", item)
	}
	for _, forbidden := range []string{"storageKey", "scene.mp4", "streamUrl", "apikey"} {
		if strings.Contains(string(mustJSON(t, item)), forbidden) {
			t.Fatalf("browse preview leaked %q", forbidden)
		}
	}
	// The media file can disappear after browse reads its ready state. A passive
	// hover request must not start an expensive generation job to repair it.
	performJSONRequest(t, routes, http.MethodGet, wantURL, nil, http.StatusNotFound)
	asset := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/generated-assets/"+assetID, nil, http.StatusOK)
	if asset["jobId"] != started["job"].(map[string]any)["id"] || asset["attemptCount"] != float64(1) {
		t.Fatalf("missing browse preview started generation: %#v", asset)
	}
}

type gatedPreviewRunner struct {
	instantGeneratedAssetRunner
	permits <-chan struct{}
}

func TestSceneBrowseExposesCurrentScrubberWithoutGeneratingOnRead(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "scrubber-admin", Roles: []string{"admin"}}},
		Scenes: database, Catalog: catalogread.New(database),
	})
	routes := handler.Routes()
	browseURL := "/api/v1/libraries/" + library.ID + "/scenes?limit=10"
	read := func() map[string]any {
		t.Helper()
		return performJSONRequest(t, routes, http.MethodGet, browseURL, nil, http.StatusOK)["items"].([]any)[0].(map[string]any)
	}
	if item := read(); item["scrubberState"] != "missing" || item["scrubberUrl"] != "" {
		t.Fatalf("missing scrubber availability: %#v", item)
	}
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	params := storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: rendition["id"].(string),
		Width: 160, Height: 90, IntervalMS: 10000, Columns: 1, Rows: 6}
	runner := instantGeneratedAssetRunner{database: database}
	var manifest storage.GeneratedAsset
	for _, kind := range []storage.SeekAssetKind{storage.SeekAssetSprite, storage.SeekAssetVTT} {
		params.Kind = kind
		asset, job, _, err := database.RequestSeekAsset(ctx, library.ID, rendition["blob"].(map[string]any)["id"].(string), "browse-"+string(kind), params)
		if err != nil {
			t.Fatal(err)
		}
		manifest, err = runner.Run(ctx, asset.ID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if kind == storage.SeekAssetSprite {
			params = storage.SeekAssetParameters{RenditionID: params.RenditionID, SpriteAssetID: asset.ID}
		}
	}
	wantURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + manifest.ID + "/content"
	if item := read(); item["scrubberState"] != "ready" || item["scrubberUrl"] != wantURL {
		t.Fatalf("ready timeline missing from browse: %#v", item)
	}
	params = storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: params.RenditionID,
		Width: 160, Height: 90, IntervalMS: 20000, Columns: 1, Rows: 3}
	replacement, job, _, err := database.RequestSeekAsset(ctx, library.ID, rendition["blob"].(map[string]any)["id"].(string), "replacement-sprite", params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, replacement.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	params = storage.SeekAssetParameters{Kind: storage.SeekAssetVTT, RenditionID: params.RenditionID, SpriteAssetID: replacement.ID}
	if _, _, _, err := database.RequestSeekAsset(ctx, library.ID, rendition["blob"].(map[string]any)["id"].(string), "replacement-timeline", params); err != nil {
		t.Fatal(err)
	}
	if item := read(); item["scrubberState"] != "pending" || item["scrubberUrl"] != "" {
		t.Fatalf("browse reused an obsolete timeline: %#v", item)
	}
}

func (runner gatedPreviewRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	select {
	case <-runner.permits:
		return runner.instantGeneratedAssetRunner.Run(ctx, assetID, jobID)
	case <-ctx.Done():
		return storage.GeneratedAsset{}, ctx.Err()
	}
}

func TestSceneBrowseDoesNotFallBackToAnObsoletePreviewRecipe(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	permits := make(chan struct{}, 1)
	permits <- struct{}{}
	service.SetGeneratedAssetRunner(gatedPreviewRunner{instantGeneratedAssetRunner: instantGeneratedAssetRunner{database: database}, permits: permits})
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "preview-admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       service,
		JobRecords: database,
		Scenes:     database,
		Catalog:    catalogread.New(database),
	})
	routes := handler.Routes()
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	input := map[string]any{"blobId": rendition["blob"].(map[string]any)["id"], "renditionId": rendition["id"],
		"type": "preview", "idempotencyKey": "original-preview", "width": 320, "height": 180, "durationMs": 2000}
	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/seek", input, http.StatusAccepted)
	assetID := started["asset"].(map[string]any)["id"].(string)
	var asset map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		asset = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/generated-assets/"+assetID, nil, http.StatusOK)
		if asset["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if asset["status"] != "ready" {
		t.Fatalf("original preview did not become ready: %#v", asset)
	}
	input["idempotencyKey"] = "replacement-preview"
	input["startMs"] = 1000
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/seek", input, http.StatusAccepted)
	browse := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?limit=10", nil, http.StatusOK)
	item := browse["items"].([]any)[0].(map[string]any)
	if item["previewState"] != "pending" || item["previewUrl"] != "" {
		t.Fatalf("browse fell back to an obsolete ready preview: %#v", item)
	}
}

func TestScenePreviewContentKeepsRangeLibraryAndPolicyBoundaries(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	root := t.TempDir()
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database, root: root})
	t.Cleanup(func() { _ = service.Close() })
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "preview-admin", Roles: []string{"admin"}}},
		Audit:          database,
		Jobs:           service,
		JobRecords:     database,
		Scenes:         database,
		Catalog:        catalogread.New(database),
		ClientPolicies: database,
	})
	routes := admin.Routes()
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/seek",
		map[string]any{"blobId": rendition["blob"].(map[string]any)["id"], "renditionId": rendition["id"], "type": "preview",
			"idempotencyKey": "readable-preview", "width": 320, "height": 180, "durationMs": 2000}, http.StatusAccepted)
	var previewURL string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		browse := performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/scenes?limit=10", nil, http.StatusOK)
		previewURL, _ = browse["items"].([]any)[0].(map[string]any)["previewUrl"].(string)
		if previewURL != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if previewURL == "" {
		t.Fatal("preview URL did not become ready")
	}
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "preview-reader", Roles: []string{"user"}}},
		ImageGalleries:     database,
		GeneratedAssetRoot: root,
		ClientPolicies:     database,
	})
	userRoutes := user.Routes()
	request := httptest.NewRequest(http.MethodGet, previewURL, nil)
	request.Header.Set("Range", "bytes=0-3")
	response := httptest.NewRecorder()
	userRoutes.ServeHTTP(response, request)
	if response.Code != http.StatusPartialContent || response.Body.String() != "recr" ||
		response.Header().Get("Content-Type") != "video/mp4" || response.Header().Get("Content-Range") != "bytes 0-3/19" {
		t.Fatalf("preview range delivery drifted: %d %#v %q", response.Code, response.Header(), response.Body.String())
	}
	head := httptest.NewRecorder()
	userRoutes.ServeHTTP(head, httptest.NewRequest(http.MethodHead, previewURL, nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("preview HEAD was not metadata-only: %d %#v", head.Code, head.Header())
	}
	performJSONRequest(t, userRoutes, http.MethodGet, strings.Replace(previewURL, library.ID, "other-library", 1), nil, http.StatusNotFound)
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/client-policy/scopes/library/"+library.ID,
		map[string]any{"expectedRevision": 0, "policy": map[string]any{"imagesAllowed": false}}, http.StatusOK)
	denied := performJSONRequest(t, userRoutes, http.MethodGet, previewURL, nil, http.StatusForbidden)
	if denied["error"].(map[string]any)["code"] != "images_disabled_by_policy" {
		t.Fatalf("preview bypassed the media policy: %#v", denied)
	}
}

func TestOldCardPreviewsKeepPlayingWithBoundedReplacements(t *testing.T) {
	ctx := context.Background()
	database, library, _ := createHTTPCatalogFixture(t)
	root := t.TempDir()
	runner := instantGeneratedAssetRunner{database: database, root: root}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("fixture source: %+v, %v", locations, err)
	}
	now := time.Now()
	files := make([]storage.ObservedFile, 50)
	for i := range files {
		files[i] = storage.ObservedFile{LibraryID: library.ID, SourceID: locations[0].SourceID,
			RelativePath: fmt.Sprintf("card-%d.mp4", i), SHA256: fmt.Sprintf("%064x", i+1),
			Size: 42, ModifiedAt: now, ObservedAt: now}
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		t.Fatal(err)
	}
	locations, err = database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, location := range locations {
		if location.RelativePath == "scene.mp4" {
			continue
		}
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: location.RelativePath,
			Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: location.BlobID, Label: "Original",
					Container: "mp4", VideoCodec: "h264", Width: 1920, Height: 1080, DurationMS: 60_000}},
			}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		rendition := graph.Editions[0].Presentations[0].Renditions[0].Rendition
		asset, job, created, err := database.RequestSeekAsset(ctx, library.ID, rendition.BlobID, "old-"+rendition.ID,
			storage.SeekAssetParameters{Kind: storage.SeekAssetPreview, RenditionID: rendition.ID,
				Width: 320, Height: 180, DurationMS: 10_000})
		if err != nil || !created {
			t.Fatalf("seed old preview = %+v, %t, %v", asset, created, err)
		}
		if _, err := runner.Run(ctx, asset.ID, job.ID); err != nil {
			t.Fatal(err)
		}
		urls = append(urls, "/api/v1/libraries/"+library.ID+"/generated-assets/"+asset.ID+"/content")
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(gatedPreviewRunner{instantGeneratedAssetRunner: runner, permits: make(chan struct{})})
	t.Cleanup(func() { _ = service.Close() })
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "preview-reader", Roles: []string{"user"}}},
		Jobs: service, ImageGalleries: database, GeneratedAssetRoot: root,
	}).Routes()
	setWindow := func(percent int64) {
		t.Helper()
		sampling := storage.PreviewSampling{Start: storage.PreviewSkip{Unit: storage.PreviewSkipPercent, Value: percent},
			End: storage.PreviewSkip{Unit: storage.PreviewSkipSeconds, Value: 1}}
		if err := database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard", PreviewSampling: &sampling}); err != nil {
			t.Fatal(err)
		}
	}
	fetch := func(url string) {
		request := httptest.NewRequest(http.MethodGet, url, nil)
		request.Header.Set("Range", "bytes=0-3")
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		if response.Code != http.StatusPartialContent || response.Body.String() != "recr" {
			t.Errorf("old preview content = %d %q", response.Code, response.Body.String())
		}
	}
	active := func() []storage.Job {
		t.Helper()
		jobs, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Type: storage.JobTypeGeneratedAsset, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		var active []storage.Job
		for _, job := range jobs {
			if storage.JobRequestViewedPreview(string(job.RequestJSON)) && (job.Status == storage.JobQueued || job.Status == storage.JobRunning) {
				active = append(active, job)
			}
		}
		return active
	}

	setWindow(20)
	for range 3 {
		fetch(urls[0])
	}
	first := active()
	if len(first) != 1 {
		t.Fatalf("repeated requests queued %d jobs, want exactly one", len(first))
	}
	setWindow(30)
	fetch(urls[0])
	if next := active(); len(next) != 1 || next[0].ID != first[0].ID {
		t.Fatalf("setting change replaced the in-flight job: before %+v, after %+v", first, next)
	}
	var requests sync.WaitGroup
	for _, url := range urls {
		requests.Go(func() { fetch(url) })
	}
	requests.Wait()
	if current := active(); len(current) < 1 || len(current) > 2 {
		t.Fatalf("50 card requests left %d jobs active, want at most two for the library", len(current))
	}
	// Recheck every card after the concurrent requests. A nonblocking
	// admission lock alone must not let sequential requests fill the lane.
	for _, url := range urls {
		fetch(url)
	}
	if current := active(); len(current) != 2 {
		t.Fatalf("card rechecks left %d jobs active, want the two library slots", len(current))
	}

}
