package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type instantGeneratedAssetRunner struct {
	database *storage.Database
	root     string
	// completed, when set, receives each asset after CompleteGeneratedAsset
	// has committed it, so tests can wait for a repair to finish rather than
	// for its file, which is written before the asset is marked ready.
	completed chan<- storage.GeneratedAsset
}

func (runner instantGeneratedAssetRunner) Capabilities(context.Context) ([]generatedassets.Capability, error) {
	return []generatedassets.Capability{{Key: "software:default:thumbnail:unprobed", DeviceID: "default",
		Backend: "software", Operation: "thumbnail", Packaged: true,
		Visible: true, Usable: true, Healthy: true, Eligible: true}}, nil
}

// The fake runs no hardware: fingerprints decode in software, no playback
// encoder is sensed and capability results are not recorded.
func (instantGeneratedAssetRunner) FingerprintHardwareReady(context.Context) bool { return false }

func (instantGeneratedAssetRunner) SensedPlaybackEncoder(context.Context) (generatedassets.Capability, bool, error) {
	return generatedassets.Capability{}, false, nil
}

func (instantGeneratedAssetRunner) RecordCapabilityResult(string, bool) {}

func (runner instantGeneratedAssetRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	work, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID)
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	if err := runner.database.StartGeneratedAssetAttempt(ctx, assetID, jobID, "software", "software:default:thumbnail:unprobed"); err != nil {
		return storage.GeneratedAsset{}, err
	}
	if runner.root != "" {
		path := filepath.Join(runner.root, filepath.FromSlash(work.StorageKey))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return storage.GeneratedAsset{}, err
		}
		if err := os.WriteFile(path, []byte("recreated-thumbnail"), 0o640); err != nil {
			return storage.GeneratedAsset{}, err
		}
	}
	asset, err := runner.database.CompleteGeneratedAsset(ctx, assetID, jobID, work.StorageKey, strings.Repeat("a", 64), 128)
	if err == nil && runner.completed != nil {
		select {
		case runner.completed <- asset:
		case <-ctx.Done():
		}
	}
	return asset, err
}

func TestGeneratedThumbnailLifecycleIsManagedThroughAdminPublicSeam(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	locations, err := database.ListFileLocations(context.Background(), library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("list HTTP generated asset source: %#v, %v", locations, err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create generated asset job service: %v", err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "asset-admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       service,
		JobRecords: database,
		Scenes:     database,
		Catalog:    catalogread.New(database),
	})
	routes := handler.Routes()

	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/thumbnails",
		map[string]any{"blobId": locations[0].BlobID, "idempotencyKey": "thumbnail-http-1",
			"width": 640, "height": 360, "timestampMs": 1000}, http.StatusAccepted)
	assetID := started["asset"].(map[string]any)["id"].(string)
	var detail map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		detail = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/generated-assets/"+assetID, nil, http.StatusOK)
		if detail["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if detail["status"] != "ready" || detail["checksum"] == "" || len(detail["attempts"].([]any)) != 1 {
		t.Fatalf("generated asset detail omitted terminal identity/history: %#v", detail)
	}
	if _, leaked := detail["storageKey"]; leaked {
		t.Fatalf("generated asset response exposed an internal storage path: %#v", detail)
	}
	listed := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/generated-assets?status=ready&limit=10", nil, http.StatusOK)
	if len(listed["items"].([]any)) != 1 {
		t.Fatalf("generated asset list omitted ready item: %#v", listed)
	}
	clipStarted := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/clips",
		map[string]any{"blobId": locations[0].BlobID, "idempotencyKey": "clip-http-1",
			"width": 640, "height": 360, "startMs": 0, "durationMs": 2000}, http.StatusAccepted)
	clipID := clipStarted["asset"].(map[string]any)["id"].(string)
	var clipDetail map[string]any
	clipDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(clipDeadline) {
		clipDetail = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/generated-assets/"+clipID, nil, http.StatusOK)
		if clipDetail["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if clipDetail["status"] != "ready" || clipDetail["type"] != "clip" {
		t.Fatalf("clip asset did not complete through the public seam: %#v", clipDetail)
	}
	graph, err := database.GetCanonicalSceneGraph(context.Background(), scene.ID)
	if err != nil {
		t.Fatalf("get seek fixture graph: %v", err)
	}
	renditionID := graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID
	seekStarted := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/seek",
		map[string]any{"blobId": locations[0].BlobID, "idempotencyKey": "heatmap-http-1",
			"type": "heatmap", "renditionId": renditionID}, http.StatusAccepted)
	heatmapID := seekStarted["asset"].(map[string]any)["id"].(string)
	var heatmapDetail map[string]any
	heatmapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(heatmapDeadline) {
		heatmapDetail = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/generated-assets/"+heatmapID, nil, http.StatusOK)
		if heatmapDetail["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if heatmapDetail["status"] != "ready" || heatmapDetail["type"] != "heatmap" ||
		heatmapDetail["generatorVersion"] != "seek-heatmap-v1" {
		t.Fatalf("seek asset did not complete through the public seam: %#v", heatmapDetail)
	}
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	seekAssets := rendition["seekAssets"].([]any)
	if len(seekAssets) != 6 {
		t.Fatalf("canonical rendition omitted the complete seek asset manifest: %#v", seekAssets)
	}
	readyHeatmap := seekAssets[4].(map[string]any)
	if readyHeatmap["type"] != "heatmap" || readyHeatmap["status"] != "ready" || readyHeatmap["url"] == "" {
		t.Fatalf("canonical rendition did not expose ready heatmap state: %#v", readyHeatmap)
	}
	transcodeStarted := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/renditions/"+renditionID+"/transcodes",
		map[string]any{"idempotencyKey": "transcode-http-1", "capabilities": map[string]any{
			"containers": []string{"mp4"}, "videoCodecs": []string{"h264"}, "audioCodecs": []string{"aac"},
			"subtitleFormats": []string{"webvtt"}, "hdrFormats": []string{}, "maxWidth": 320,
			"maxHeight": 180, "maxBitrate": 1_000_000, "projections": []string{"rectilinear"},
			"stereoLayouts": []string{"mono"}, "vrViewModes": []string{}, "preferredSourceIds": []string{},
			"allowRemux": true, "allowTranscode": true,
		}}, http.StatusAccepted)
	transcodeAsset := transcodeStarted["asset"].(map[string]any)
	if transcodeAsset["type"] != "transcoded_rendition" || transcodeAsset["parameters"] == nil {
		t.Fatalf("generated rendition contract omitted its durable plan: %#v", transcodeStarted)
	}
	regenerated := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/generated-assets/"+assetID+"/regenerate",
		map[string]any{"idempotencyKey": "regenerate-http-1"}, http.StatusAccepted)
	if regenerated["asset"].(map[string]any)["id"] != assetID {
		t.Fatalf("regeneration replaced immutable asset identity: %#v", regenerated)
	}
	capabilities := performJSONRequest(t, routes, http.MethodGet, "/api/v1/system/media-capabilities", nil, http.StatusOK)
	items := capabilities["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["backend"] != "software" ||
		items[0].(map[string]any)["eligible"] != true || items[0].(map[string]any)["deviceId"] != "default" {
		t.Fatalf("media capability graph was not exposed: %#v", capabilities)
	}
	reasonCodes, ok := items[0].(map[string]any)["reasonCodes"].([]any)
	if !ok || len(reasonCodes) != 0 {
		t.Fatalf("eligible media capability reasonCodes must be an empty JSON array: %#v", capabilities)
	}
}
