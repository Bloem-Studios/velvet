package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestArtworkLifecycleUsesDeterministicTargetRecipesThroughPublicSeam(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	marker, err := database.CreateSceneMarker(context.Background(), storage.CreateSceneMarkerParams{
		SceneID: scene.ID, Title: "Chapter", StartMS: 4_200,
	})
	if err != nil {
		t.Fatalf("create artwork marker: %v", err)
	}
	imageSource, err := database.CreateLibrarySource(context.Background(), storage.CreateLibrarySourceParams{
		LibraryID: library.ID, Name: "Artwork images", Kind: storage.LibrarySourceKindFilesystem,
		Locator: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatalf("create artwork image source: %v", err)
	}
	imageDigest := sha256.Sum256([]byte("artwork image"))
	if err := database.CommitObservedFiles(context.Background(), []storage.ObservedFile{{
		LibraryID: library.ID, SourceID: imageSource.ID, RelativePath: "cover.jpg",
		SHA256: hex.EncodeToString(imageDigest[:]), Size: 13, ModifiedAt: time.Now().UTC(), ObservedAt: time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("record artwork image source: %v", err)
	}
	locations, err := database.ListFileLocations(context.Background(), library.ID)
	if err != nil {
		t.Fatalf("list artwork source blob: %#v, %v", locations, err)
	}
	var imageBlobID string
	for _, location := range locations {
		if location.SourceID == imageSource.ID {
			imageBlobID = location.BlobID
		}
	}
	if imageBlobID == "" {
		t.Fatal("artwork image blob was not inventoried")
	}
	image, err := database.CreateCatalogImage(context.Background(), storage.CreateCatalogImageParams{
		LibraryID: library.ID, BlobID: imageBlobID, IdentityNamespace: "artwork-test",
		IdentityKey: "image", Title: "Artwork image",
	})
	if err != nil {
		t.Fatalf("create artwork image: %v", err)
	}
	gallery, err := database.CreateCatalogGallery(context.Background(), storage.CreateCatalogGalleryParams{
		LibraryID: library.ID, IdentityNamespace: "artwork-test", IdentityKey: "gallery",
		Name: "Artwork gallery", Kind: storage.GalleryManual, OriginDigest: strings.Repeat("a", 64),
		Items: []storage.GalleryItemInput{{ImageID: image.ID, Position: 0}},
	})
	if err != nil {
		t.Fatalf("create artwork gallery: %v", err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create artwork job service: %v", err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:          database,
		Jobs:           service,
		JobRecords:     database,
		Artwork:        database,
		Scenes:         database,
		Catalog:        catalogread.New(database),
		ImageGalleries: database,
		Entities:       database,
	})
	routes := handler.Routes()
	for index, fixture := range []struct {
		kind, id, role, version  string
		width, height, timestamp float64
	}{
		{"scene", scene.ID, "cover", "scene-cover-v1", 1280, 720, 12_000},
		{"image", image.ID, "thumbnail", "image-thumbnail-v1", 640, 640, 0},
		{"gallery", gallery.ID, "cover", "gallery-cover-v1", 640, 640, 0},
	} {
		started := performJSONRequest(t, routes, http.MethodPost,
			"/api/v1/libraries/"+library.ID+"/artwork/"+fixture.kind+"/"+fixture.id+"/"+fixture.role,
			map[string]any{"idempotencyKey": fmt.Sprintf("catalog-artwork-%d", index)}, http.StatusAccepted)
		artwork := started["artwork"].(map[string]any)
		if artwork["recipeVersion"] != fixture.version || artwork["targetId"] != fixture.id {
			t.Fatalf("unexpected %s artwork recipe: %#v", fixture.kind, started)
		}
		parameters := started["asset"].(map[string]any)["parameters"].(map[string]any)
		if parameters["width"] != fixture.width || parameters["height"] != fixture.height ||
			parameters["timestampMs"] != fixture.timestamp || parameters["recipeVersion"] != fixture.version {
			t.Fatalf("unexpected %s artwork output parameters: %#v", fixture.kind, parameters)
		}
	}
	// The generated cover completes on the job worker, not in the request. The
	// current-frame request below replaces a ready cover, so wait for that state.
	waitForArtwork(t, routes, "/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover",
		func(artwork map[string]any) bool { return artwork["status"] == "ready" })
	graph, err := database.GetCanonicalSceneGraph(context.Background(), scene.ID)
	if err != nil {
		t.Fatalf("read current-frame source rendition: %v", err)
	}
	renditionID := graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID
	currentFrame := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover",
		map[string]any{"idempotencyKey": "current-frame-1", "renditionId": renditionID,
			"timestampMs": 7_000}, http.StatusAccepted)
	currentArtwork := currentFrame["artwork"].(map[string]any)
	currentParameters := currentFrame["asset"].(map[string]any)["parameters"].(map[string]any)
	currentAssetID := currentFrame["asset"].(map[string]any)["id"].(string)
	if currentArtwork["status"] != "ready" || currentParameters["timestampMs"] != float64(7_000) ||
		currentParameters["recipeVersion"] != "scene-current-frame-v1" {
		t.Fatalf("current-frame request discarded the ready cover or lost its timestamp: %#v", currentFrame)
	}
	currentArtwork = waitForArtwork(t, routes, "/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover",
		func(artwork map[string]any) bool {
			return artwork["assetId"] == currentAssetID && artwork["status"] == "ready"
		})
	if currentArtwork["assetId"] != currentAssetID || currentArtwork["recipeVersion"] != "scene-current-frame-v1" {
		t.Fatalf("completed current-frame artwork was not promoted: %#v", currentArtwork)
	}

	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker",
		map[string]any{"idempotencyKey": "marker-artwork-1"}, http.StatusAccepted)
	artwork := started["artwork"].(map[string]any)
	if artwork["targetKind"] != "marker" || artwork["role"] != "marker" ||
		artwork["recipeVersion"] != "marker-frame-v2" || artwork["status"] != "pending" {
		t.Fatalf("unexpected marker artwork recipe: %#v", started)
	}
	assetID := started["asset"].(map[string]any)["id"].(string)
	markerParameters := started["asset"].(map[string]any)["parameters"].(map[string]any)
	if markerParameters["width"] != float64(640) || markerParameters["height"] != float64(360) ||
		markerParameters["timestampMs"] != float64(4_200) || markerParameters["recipeVersion"] != "marker-frame-v2" {
		t.Fatalf("unexpected marker artwork output parameters: %#v", markerParameters)
	}
	artwork = waitForArtwork(t, routes, "/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker",
		func(artwork map[string]any) bool { return artwork["status"] == "ready" })
	if artwork["status"] != "ready" || artwork["assetId"] != assetID ||
		!strings.Contains(artwork["url"].(string), "/generated-assets/"+assetID+"/content") {
		t.Fatalf("artwork did not become an authorized ready resource: %#v", artwork)
	}
	images := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/images?limit=10", nil, http.StatusOK)["items"].([]any)
	if !responseItemHasReadyArtwork(images, image.ID) {
		t.Fatalf("image browse did not expose selected artwork: %#v", images)
	}
	galleries := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/galleries?limit=10", nil, http.StatusOK)["items"].([]any)
	if !responseItemHasReadyArtwork(galleries, gallery.ID) {
		t.Fatalf("gallery browse did not expose selected artwork: %#v", galleries)
	}
	markers := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/scenes/"+scene.ID+"/markers?limit=10", nil, http.StatusOK)["items"].([]any)
	if len(markers) != 1 || markers[0].(map[string]any)["artwork"].(map[string]any)["status"] != "ready" {
		t.Fatalf("marker browse did not expose selected artwork: %#v", markers)
	}
	for _, forbidden := range []string{"storageKey", "/media/", "/data/"} {
		if strings.Contains(string(mustJSON(t, artwork)), forbidden) {
			t.Fatalf("artwork leaked %q: %#v", forbidden, artwork)
		}
	}
	browse := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?limit=10", nil, http.StatusOK)
	browseItems := browse["items"].([]any)
	if len(browseItems) != 1 || browseItems[0].(map[string]any)["artworkState"] != "ready" ||
		!strings.Contains(browseItems[0].(map[string]any)["artworkUrl"].(string), "/generated-assets/") {
		t.Fatalf("scene browse did not expose selected authorized artwork: %#v", browse)
	}
	performJSONRequest(t, routes, http.MethodDelete,
		"/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker", nil, http.StatusNoContent)
	missing := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker", nil, http.StatusOK)
	if missing["status"] != "missing" || missing["assetId"] != "" {
		t.Fatalf("artwork reset did not round-trip: %#v", missing)
	}
	if _, err := database.BindAutomaticArtwork(context.Background(), storage.ArtworkRecipe{
		LibraryID: library.ID, TargetKind: storage.ArtworkTargetScene, TargetID: scene.ID, Role: "cover", Version: "provider-scene-cover-v1", PriorityKey: "fixture/image-1",
	}, assetID, "system:metadata-provider"); err != nil {
		t.Fatal(err)
	}
	withCandidates := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover", nil, http.StatusOK)
	candidates, ok := withCandidates["candidates"].([]any)
	if !ok {
		t.Fatalf("artwork alternatives missing: %#v", withCandidates)
	}
	var candidate map[string]any
	for _, raw := range candidates {
		item := raw.(map[string]any)
		if item["assetId"] == assetID {
			candidate = item
			break
		}
	}
	if withCandidates["assetId"] != currentAssetID || candidate == nil ||
		candidate["status"] != "ready" || candidate["selected"] != false || candidate["source"] != "fixture" {
		t.Fatalf("alternative is not selectable authorized artwork: %#v", candidate)
	}
	emptyItems := []storage.GalleryItemInput{}
	if _, err := database.UpdateCatalogGallery(context.Background(), library.ID, gallery.ID,
		storage.UpdateCatalogGalleryParams{Items: &emptyItems}); err != nil {
		t.Fatalf("remove implicit gallery cover source: %v", err)
	}
	galleryArtwork := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/artwork/gallery/"+gallery.ID+"/cover", nil, http.StatusOK)
	if galleryArtwork["status"] != "missing" {
		t.Fatalf("implicit gallery recipe change retained obsolete artwork: %#v", galleryArtwork)
	}
}

// waitForArtwork polls an artwork resource until done holds. The generated
// asset completes on the job worker after the request returns, so the wait is
// on that state; the bound only ends a worker that never finishes.
func waitForArtwork(t *testing.T, routes http.Handler, path string, done func(map[string]any) bool) map[string]any {
	t.Helper()
	var artwork map[string]any
	deadline := time.Now().Add(30 * time.Second)
	for {
		artwork = performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
		if done(artwork) || time.Now().After(deadline) {
			return artwork
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func responseItemHasReadyArtwork(items []any, id string) bool {
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok || item["id"] != id {
			continue
		}
		artwork, ok := item["artwork"].(map[string]any)
		return ok && artwork["status"] == "ready" && artwork["url"] != ""
	}
	return false
}

func TestArtworkPublicSeamRejectsCrossLibrarySelection(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	other, err := database.CreateLibrary(context.Background(), storage.CreateLibraryParams{Name: "Other artwork"})
	if err != nil {
		t.Fatalf("create other artwork library: %v", err)
	}
	service, _ := jobservice.New(database)
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       service,
		JobRecords: database,
		Artwork:    database,
	})
	performJSONRequest(t, handler.Routes(), http.MethodPut,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover",
		map[string]any{"assetId": other.ID}, http.StatusBadRequest)
}

func TestArtworkPublicSeamSelectsManualCoverForEmptyGallery(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	graph, err := database.GetCanonicalSceneGraph(context.Background(), scene.ID)
	if err != nil {
		t.Fatalf("get source scene: %v", err)
	}
	blobID := graph.Editions[0].Presentations[0].Renditions[0].Rendition.BlobID
	gallery, err := database.CreateCatalogGallery(context.Background(), storage.CreateCatalogGalleryParams{
		LibraryID: library.ID, IdentityNamespace: "manual", IdentityKey: "empty-artwork",
		Name: "Empty gallery", Kind: storage.GalleryManual, OriginDigest: strings.Repeat("e", 64),
	})
	if err != nil {
		t.Fatalf("create empty gallery: %v", err)
	}
	asset, job, _, err := database.RequestThumbnail(context.Background(), library.ID, blobID,
		"manual-empty-gallery", storage.ThumbnailParameters{Width: 640, Height: 640})
	if err != nil {
		t.Fatalf("request manual artwork asset: %v", err)
	}
	if _, err := database.ClaimGeneratedAsset(context.Background(), asset.ID, job.ID); err != nil {
		t.Fatalf("claim manual artwork asset: %v", err)
	}
	if _, err := database.CompleteGeneratedAsset(context.Background(), asset.ID, job.ID,
		"manual.jpg", strings.Repeat("a", 64), 10); err != nil {
		t.Fatalf("complete manual artwork asset: %v", err)
	}
	service, _ := jobservice.New(database)
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       service,
		JobRecords: database,
		Artwork:    database,
	})
	selected := performJSONRequest(t, handler.Routes(), http.MethodPut,
		"/api/v1/libraries/"+library.ID+"/artwork/gallery/"+gallery.ID+"/cover",
		map[string]any{"assetId": asset.ID}, http.StatusOK)
	if selected["assetId"] != asset.ID || selected["recipeVersion"] != "manual-selection-v1" ||
		selected["status"] != "ready" {
		t.Fatalf("manual empty-gallery cover did not round-trip: %#v", selected)
	}
}

func TestArtworkPublicSeamPreservesManualMarkerSelectionAfterTimestampEdit(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	marker, err := database.CreateSceneMarker(context.Background(), storage.CreateSceneMarkerParams{
		SceneID: scene.ID, Title: "Manual marker", StartMS: 1_000,
	})
	if err != nil {
		t.Fatalf("create manual marker: %v", err)
	}
	recipe, err := database.ResolveArtworkRecipe(context.Background(), library.ID, storage.ArtworkTargetMarker,
		marker.ID, "marker")
	if err != nil {
		t.Fatalf("resolve manual marker source: %v", err)
	}
	asset, job, _, err := database.RequestThumbnail(context.Background(), library.ID, recipe.BlobID,
		"manual-marker-selection", storage.ThumbnailParameters{Width: 640, Height: 360})
	if err != nil {
		t.Fatalf("request marker artwork: %v", err)
	}
	if _, err := database.ClaimGeneratedAsset(context.Background(), asset.ID, job.ID); err != nil {
		t.Fatalf("claim marker artwork: %v", err)
	}
	if _, err := database.CompleteGeneratedAsset(context.Background(), asset.ID, job.ID,
		"marker.jpg", strings.Repeat("b", 64), 10); err != nil {
		t.Fatalf("complete marker artwork: %v", err)
	}
	service, _ := jobservice.New(database)
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:      database,
		Jobs:       service,
		JobRecords: database,
		Artwork:    database,
		Entities:   database,
	})
	routes := handler.Routes()
	performJSONRequest(t, routes, http.MethodPut,
		"/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker",
		map[string]any{"assetId": asset.ID}, http.StatusOK)
	performJSONRequest(t, routes, http.MethodPatch,
		"/api/v1/scenes/"+scene.ID+"/markers/"+marker.ID,
		map[string]any{"startMs": 2_000}, http.StatusOK)
	selected := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/artwork/marker/"+marker.ID+"/marker", nil, http.StatusOK)
	if selected["assetId"] != asset.ID || selected["recipeVersion"] != "manual-selection-v1" {
		t.Fatalf("timestamp edit erased manual artwork selection: %#v", selected)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode JSON fixture: %v", err)
	}
	return encoded
}
