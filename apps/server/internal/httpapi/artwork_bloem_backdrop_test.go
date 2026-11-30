package httpapi_test

import (
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// Bloem: a scene's backdrop uploads and reads through the same routes as its
// cover, is fitted into 1920x1080, and leaves the cover alone.
func TestSceneBackdropUploadLeavesCoverAlone(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "artwork-admin", Roles: []string{"admin"}}},
		Audit: database, Jobs: service, JobRecords: database, Artwork: database, LibrarySources: database,
		GeneratedAssetRoot: t.TempDir(), Scenes: database, ImageGalleries: database,
	}).Routes()
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13, 73, 72, 68, 82,
		0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 31, 21, 196, 137,
		0, 0, 0, 13, 73, 68, 65, 84, 8, 215, 99, 248, 207, 192, 240, 31, 0,
		5, 0, 1, 255, 137, 153, 61, 29, 0, 0, 0, 0, 73, 69, 78, 68, 174, 66, 96, 130}
	base := "/api/v1/libraries/" + library.ID + "/artwork/scene/" + scene.ID
	body := map[string]any{"filename": "a.png", "dataBase64": base64.StdEncoding.EncodeToString(png)}
	performJSONRequest(t, routes, http.MethodPost, base+"/cover/upload", body, http.StatusAccepted)
	uploaded := performJSONRequest(t, routes, http.MethodPost, base+"/backdrop/upload", body, http.StatusAccepted)
	parameters := uploaded["asset"].(map[string]any)["parameters"].(map[string]any)
	if parameters["width"] != float64(1920) || parameters["height"] != float64(1080) {
		t.Fatalf("backdrop is not fitted into 1920x1080: %#v", parameters)
	}
	var cover, backdrop map[string]any
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		cover = performJSONRequest(t, routes, http.MethodGet, base+"/cover", nil, http.StatusOK)
		backdrop = performJSONRequest(t, routes, http.MethodGet, base+"/backdrop", nil, http.StatusOK)
		if cover["status"] == "ready" && backdrop["status"] == "ready" {
			break
		}
	}
	if cover["role"] != "cover" || backdrop["role"] != "backdrop" || cover["status"] != "ready" ||
		backdrop["status"] != "ready" || cover["assetId"] == backdrop["assetId"] {
		t.Fatalf("cover and backdrop are not separate ready artwork: cover=%#v backdrop=%#v", cover, backdrop)
	}
}
