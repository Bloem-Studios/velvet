package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A player asks for a flat scene's seek video when it opens the
// scene; the request is a catalog read and never duplicates work.
func TestCatalogReaderRequestsAFlatSeekVideoOnDemand(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	renditionID := graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID
	for _, principal := range []httpapi.Principal{
		{Kind: httpapi.PrincipalUserDevice, Subject: "viewer", Roles: []string{"user"}, CredentialID: "quest"},
		{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}},
	} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: principal},
			Jobs: service, JobRecords: database, Scenes: database})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/scenes/"+scene.ID+"/renditions/"+renditionID+"/seek-video", nil)
		request.Header.Set("Velvet-API-Version", "v1")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("%s: seek video request = %d %s", principal.Kind, response.Code, response.Body.String())
		}
	}
	assets, err := database.ListGeneratedAssets(ctx, library.ID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, asset := range assets {
		if asset.Type == string(storage.SeekAssetVideo) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("seek video assets = %d, want one for repeated requests", count)
	}
	missing := httpapi.NewTestHandler(t, httpapi.Dependencies{Jobs: service, Scenes: database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "viewer", Roles: []string{"user"}}}})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scenes/"+scene.ID+
		"/renditions/00000000-0000-4000-8000-000000000000/seek-video", nil)
	request.Header.Set("Velvet-API-Version", "v1")
	response := httptest.NewRecorder()
	missing.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing rendition = %d", response.Code)
	}
}

// A player credential is held to the submission rate.
func TestSeekVideoRequestsAreRateLimitedPerPlayerCredential(t *testing.T) {
	ctx := context.Background()
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database})
	t.Cleanup(func() { _ = service.Close() })
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/scenes/" + scene.ID + "/renditions/" + graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID +
		"/seek-video"
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Jobs: service, JobRecords: database, Scenes: database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalUserDevice,
			Subject: "viewer", Roles: []string{"user"}, CredentialID: "quest"}}})
	routes := handler.Routes()
	last := httptest.NewRecorder()
	for range jobservice.SeekVideoSubmissionLimit + 1 {
		request := httptest.NewRequest(http.MethodPost, path, nil)
		request.Header.Set("Velvet-API-Version", "v1")
		last = httptest.NewRecorder()
		routes.ServeHTTP(last, request)
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" ||
		!strings.Contains(last.Body.String(), "seek_video_quota_exceeded") {
		t.Fatalf("submission beyond the rate = %d %s", last.Code, last.Body.String())
	}
}
