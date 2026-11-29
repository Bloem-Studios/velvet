package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// createHTTPStereoFixture is a library with a side-by-side VR 180 scene and a
// flat scene.
func createHTTPStereoFixture(t *testing.T) (*storage.Database, storage.Library, map[string]storage.CanonicalSceneGraph) {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "HTTP stereo"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "HTTP source", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{
		{LibraryID: library.ID, SourceID: source.ID, RelativePath: "vr.mp4", SHA256: strings.Repeat("e", 64),
			Size: 42, ModifiedAt: now, ObservedAt: now},
		{LibraryID: library.ID, SourceID: source.ID, RelativePath: "flat.mp4", SHA256: strings.Repeat("d", 64),
			Size: 42, ModifiedAt: now, ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	locations, _ := database.ListFileLocations(ctx, library.ID)
	scenes := map[string]storage.CanonicalSceneGraph{}
	for _, location := range locations {
		presentation := storage.CreatePresentationParams{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono",
			EyeOrder: "not_applicable", FlatViewMode: "native"}
		width, height := int64(1920), int64(1080)
		if location.RelativePath == "vr.mp4" {
			presentation = storage.CreatePresentationParams{Kind: "vr180", Projection: "equirectangular_180",
				HorizontalFOV: 180, VerticalFOV: 180, StereoLayout: "side_by_side", EyeOrder: "left_first",
				FlatViewMode: "viewport"}
			width, height = 5760, 2880
		}
		presentation.Renditions = []storage.CreateRenditionParams{{BlobID: location.BlobID, Label: "Original",
			Container: "mp4", VideoCodec: "hevc", Width: width, Height: height, DurationMS: 60_000}}
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: location.RelativePath,
			Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{presentation}}}})
		if err != nil {
			t.Fatal(err)
		}
		scenes[location.RelativePath] = graph
	}
	return database, library, scenes
}

func TestSceneBrowseExposesReadyStereoPreviewBehindThePreviewChecks(t *testing.T) {
	database, library, scenes := createHTTPStereoFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "stereo-admin", Roles: []string{"admin"}}},
		Audit: database, JobRecords: database, Scenes: database, Catalog: catalogread.New(database),
		ImageGalleries: database, GeneratedAssetRoot: root, ClientPolicies: database,
	})
	routes := admin.Routes()
	browseURL := "/api/v1/libraries/" + library.ID + "/scenes?limit=10"
	items := func() map[string]map[string]any {
		t.Helper()
		result := map[string]map[string]any{}
		for _, raw := range performJSONRequest(t, routes, http.MethodGet, browseURL, nil, http.StatusOK)["items"].([]any) {
			item := raw.(map[string]any)
			result[item["title"].(string)] = item
		}
		return result
	}
	for _, item := range items() {
		for _, field := range []string{"stereoPreviewState", "stereoPreviewUrl", "stereoPreview", "previewSource"} {
			if _, present := item[field]; present {
				t.Fatalf("scene without previews reports %s: %#v", field, item)
			}
		}
	}

	vr := scenes["vr.mp4"].Editions[0].Presentations[0].Renditions[0].Rendition
	runner := instantGeneratedAssetRunner{database: database, root: root}
	preview, previewJob, _, err := database.RequestSeekAsset(ctx, library.ID, vr.BlobID, "vr-preview",
		storage.SeekAssetParameters{Kind: storage.SeekAssetPreview, RenditionID: vr.ID, Width: 320, Height: 180,
			DurationMS: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, preview.ID, previewJob.ID); err != nil {
		t.Fatal(err)
	}
	stereo, stereoJob, _, err := database.RequestSeekAsset(ctx, library.ID, vr.BlobID, "vr-stereo",
		storage.SeekAssetParameters{Kind: storage.SeekAssetStereoPreview, RenditionID: vr.ID, Width: 480, Height: 480,
			DurationMS: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	item := items()["vr.mp4"]
	source, _ := item["previewSource"].(map[string]any)
	if item["stereoPreviewState"] != "pending" || item["stereoPreviewUrl"] != nil ||
		source["stereoLayout"] != "side_by_side" || source["eyeOrder"] != "left_first" ||
		source["projection"] != "equirectangular_180" {
		t.Fatalf("pending stereo preview exposed a URL or no layout: %#v", item)
	}
	if _, err := runner.Run(ctx, stereo.ID, stereoJob.ID); err != nil {
		t.Fatal(err)
	}
	item = items()["vr.mp4"]
	wantURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + stereo.ID + "/content"
	layout, _ := item["stereoPreview"].(map[string]any)
	if item["stereoPreviewState"] != "ready" || item["stereoPreviewUrl"] != wantURL || layout["packing"] != "side_by_side" ||
		layout["crop"] != "centre" ||
		layout["eyeWidth"] != float64(480) || layout["eyeHeight"] != float64(480) || layout["cropDegrees"] != float64(90) ||
		layout["sourceProjection"] != "equirectangular_180" || layout["sourceStereoLayout"] != "side_by_side" ||
		len(layout) != 7 {
		t.Fatalf("ready stereo preview = %#v", item)
	}
	if flat := items()["flat.mp4"]; flat["stereoPreviewState"] != nil || flat["stereoPreview"] != nil {
		t.Fatalf("flat scene reports a stereo preview: %#v", flat)
	}

	user := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "stereo-reader", Roles: []string{"user"}}},
		ImageGalleries: database, GeneratedAssetRoot: root, ClientPolicies: database,
	}).Routes()
	response := httptest.NewRecorder()
	user.ServeHTTP(response, httptest.NewRequest(http.MethodGet, wantURL, nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("stereo preview delivery = %d %#v", response.Code, response.Header())
	}
	performJSONRequest(t, user, http.MethodGet, strings.Replace(wantURL, library.ID, "other-library", 1), nil,
		http.StatusNotFound)
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/client-policy/scopes/library/"+library.ID,
		map[string]any{"expectedRevision": 0, "policy": map[string]any{"imagesAllowed": false}}, http.StatusOK)
	denied := performJSONRequest(t, user, http.MethodGet, wantURL, nil, http.StatusForbidden)
	if denied["error"].(map[string]any)["code"] != "images_disabled_by_policy" {
		t.Fatalf("stereo preview bypassed the media policy: %#v", denied)
	}
}

// The timeline's own layout is reported apart from the preview's,
// so a client crops a stereo timeline even when the scene has no preview.
func TestSceneBrowseReportsTheTimelineLayout(t *testing.T) {
	database, library, scenes := createHTTPStereoFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "timeline-admin", Roles: []string{"admin"}}},
		Audit: database, JobRecords: database, Scenes: database, Catalog: catalogread.New(database),
		ImageGalleries: database, GeneratedAssetRoot: root, ClientPolicies: database,
	}).Routes()
	runner := instantGeneratedAssetRunner{database: database, root: root}
	for name, graph := range scenes {
		rendition := graph.Editions[0].Presentations[0].Renditions[0].Rendition
		sprite, spriteJob, _, err := database.RequestSeekAsset(ctx, library.ID, rendition.BlobID, name+"-sprite",
			storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: rendition.ID, Width: 160,
				Height: 90, IntervalMS: 10_000, Columns: 3, Rows: 2})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runner.Run(ctx, sprite.ID, spriteJob.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := database.RequestSeekAsset(ctx, library.ID, rendition.BlobID, name+"-vtt",
			storage.SeekAssetParameters{Kind: storage.SeekAssetVTT, RenditionID: rendition.ID,
				SpriteAssetID: sprite.ID}); err != nil {
			t.Fatal(err)
		}
	}
	items := map[string]map[string]any{}
	for _, raw := range performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/scenes?limit=10",
		nil, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		items[item["title"].(string)] = item
	}
	vr, _ := items["vr.mp4"]["scrubberSource"].(map[string]any)
	if _, preview := items["vr.mp4"]["previewSource"]; preview || len(vr) != 3 ||
		vr["stereoLayout"] != "side_by_side" || vr["eyeOrder"] != "left_first" ||
		vr["projection"] != "equirectangular_180" {
		t.Fatalf("VR scene with a timeline and no preview = %#v", items["vr.mp4"])
	}
	flat, _ := items["flat.mp4"]["scrubberSource"].(map[string]any)
	if flat["stereoLayout"] != "mono" || flat["eyeOrder"] != "not_applicable" {
		t.Fatalf("flat scene timeline layout = %#v", items["flat.mp4"])
	}
}

func TestSeekRequestsCannotAskForAStereoPreview(t *testing.T) {
	database, library, scenes := createHTTPStereoFixture(t)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "stereo-admin", Roles: []string{"admin"}}},
		Audit: database, Jobs: nil, JobRecords: database, Scenes: database, Catalog: catalogread.New(database),
	})
	vr := scenes["vr.mp4"].Editions[0].Presentations[0].Renditions[0].Rendition
	refused := performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/libraries/"+library.ID+"/generated-assets/seek",
		map[string]any{"blobId": vr.BlobID, "renditionId": vr.ID, "type": "preview_stereo", "idempotencyKey": "stereo",
			"width": 480, "height": 480, "startMs": 0, "durationMs": 10000}, http.StatusBadRequest)
	if refused["error"].(map[string]any)["code"] != "invalid_generated_asset_request" {
		t.Fatalf("stereo seek request = %#v", refused)
	}
}
