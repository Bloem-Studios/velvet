package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

func TestArtworkUploadSelectsManagedCoverWithoutCreatingCatalogImage(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create artwork upload job service: %v", err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })

	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:              database,
		Jobs:               service,
		JobRecords:         database,
		Artwork:            database,
		LibrarySources:     database,
		GeneratedAssetRoot: t.TempDir(),
		Scenes:             database,
		ImageGalleries:     database,
	})
	routes := handler.Routes()

	before := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/images?limit=10", nil, http.StatusOK)
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82,
		0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 31, 21, 196, 137,
		0, 0, 0, 13, 73, 68, 65, 84, 8, 215, 99, 248, 207, 192, 240, 31, 0,
		5, 0, 1, 255, 137, 153, 61, 29, 0, 0, 0, 0, 73, 69, 78, 68, 174, 66, 96, 130}
	// A small encoded image can declare a decoded area that is too costly to
	// admit. DecodeConfig reads its valid header before any native processing.
	oversized := append([]byte(nil), png...)
	binary.BigEndian.PutUint32(oversized[16:20], 6000)
	binary.BigEndian.PutUint32(oversized[20:24], 6000)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover/upload",
		map[string]any{"filename": "oversized.png", "dataBase64": base64.StdEncoding.EncodeToString(oversized)},
		http.StatusBadRequest)
	uploaded := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover/upload",
		map[string]any{"filename": "clipboard.png", "dataBase64": base64.StdEncoding.EncodeToString(png)},
		http.StatusAccepted)
	artwork := uploaded["artwork"].(map[string]any)
	if artwork["targetId"] != scene.ID || artwork["recipeVersion"] != "manual-selection-v1" {
		t.Fatalf("upload did not become protected manual artwork: %#v", uploaded)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		artwork = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover", nil, http.StatusOK)
		if artwork["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if artwork["status"] != "ready" || artwork["assetId"] == "" {
		t.Fatalf("uploaded artwork did not become ready: %#v", artwork)
	}
	originalID := artwork["assetId"].(string)
	framing := map[string]any{"sourceAssetId": originalID, "x": 0.25, "y": 0.0, "width": 0.5, "height": 1.0}
	cropped := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover/upload",
		map[string]any{"filename": "crop.png", "dataBase64": base64.StdEncoding.EncodeToString(png), "framing": framing},
		http.StatusAccepted)
	cropID := cropped["asset"].(map[string]any)["id"].(string)
	if cropID == originalID {
		t.Fatal("crop replaced the original asset identity")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		artwork = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover", nil, http.StatusOK)
		if artwork["assetId"] == cropID && artwork["status"] == "ready" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if artwork["assetId"] != cropID || artwork["framing"] == nil || artwork["framingSourceUrl"] == "" {
		t.Fatalf("crop did not retain reversible framing: %#v", artwork)
	}
	storedFraming := artwork["framing"].(map[string]any)
	if storedFraming["sourceAssetId"] != originalID || storedFraming["x"] != 0.25 || storedFraming["width"] != 0.5 {
		t.Fatalf("framing changed: %#v", storedFraming)
	}
	framing["x"] = 0.75
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover/upload",
		map[string]any{"dataBase64": base64.StdEncoding.EncodeToString(png), "framing": framing}, http.StatusBadRequest)
	restored := performJSONRequest(t, routes, http.MethodPut,
		"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover",
		map[string]any{"assetId": originalID}, http.StatusOK)
	if restored["assetId"] != originalID || restored["framing"] != nil {
		t.Fatalf("full image did not restore the original: %#v", restored)
	}
	after := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/images?limit=10", nil, http.StatusOK)
	if after["total"] != before["total"] {
		t.Fatalf("uploaded artwork leaked into Images: before=%#v after=%#v", before, after)
	}

	sources := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/sources", nil, http.StatusOK)
	for _, raw := range sources["items"].([]any) {
		if raw.(map[string]any)["systemManaged"] == true {
			t.Fatalf("managed artwork source leaked into user locations: %#v", sources)
		}
	}
	locations, err := database.ListFileLocations(context.Background(), library.ID)
	if err != nil || len(locations) < 2 {
		t.Fatalf("uploaded original was not retained as managed media: %#v, %v", locations, err)
	}
	for _, location := range locations {
		if filepath.IsAbs(location.RelativePath) {
			t.Fatalf("managed location exposed an absolute relative path: %#v", location)
		}
	}
}

func TestArtworkURLUploadRejectsNonHTTPSAndPrivateDestinations(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	service, _ := jobservice.New(database)
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit:              database,
		Jobs:               service,
		JobRecords:         database,
		Artwork:            database,
		GeneratedAssetRoot: t.TempDir(),
	})
	routes := handler.Routes()

	for _, remote := range []string{"http://example.com/poster.jpg", "https://127.0.0.1/poster.jpg"} {
		performJSONRequest(t, routes, http.MethodPost,
			"/api/v1/libraries/"+library.ID+"/artwork/scene/"+scene.ID+"/cover/upload",
			map[string]any{"url": remote}, http.StatusBadRequest)
	}
}
