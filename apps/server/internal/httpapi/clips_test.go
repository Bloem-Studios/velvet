package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Saved clips are user data: Core forwards each one as a typed
// home-rails.v8 operation and stores nothing.
func TestClipsForwardTypedOperations(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	alice := extensions.ActorSubject(true, "https://issuer.example", "alice")
	before := time.Now().UTC()
	at := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	stored := &userdata.Clip{ID: "clip-1", SceneID: scene.ID, StartMS: 754_000, EndMS: 790_500, Name: "Beach 12:34–13:10",
		CreatedAt: at, UpdatedAt: at}

	provider.result = userdata.Result{Clip: stored}
	saved := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-1"),
		map[string]any{"sceneId": scene.ID, "startMs": 754_000, "endMs": 790_500, "name": "Beach 12:34–13:10"},
		http.StatusOK)
	sent := provider.request
	if sent.Operation != userdata.OpPutClip || sent.ClipID != "clip-1" || sent.Clip == nil || sent.Clip.SceneID != scene.ID ||
		sent.Clip.StartMS != 754_000 || sent.Clip.EndMS != 790_500 || sent.Clip.Name != "Beach 12:34–13:10" ||
		sent.ClearGeneration == nil || *sent.ClearGeneration != 0 || sent.At.Before(before) ||
		provider.subject != alice || provider.role != "user" {
		t.Fatalf("put_clip was forwarded wrongly: %#v", provider)
	}
	if saved["id"] != "clip-1" || saved["sceneId"] != scene.ID || saved["startMs"] != 754_000.0 ||
		saved["createdAt"] != at.Format(time.RFC3339) || len(saved) != 7 {
		t.Fatalf("the stored clip was not answered: %#v", saved)
	}

	provider.result = userdata.Result{Clips: []userdata.Clip{*stored}}
	listed := performJSONRequest(t, routes, http.MethodGet, "/api/v1/clips", nil, http.StatusOK)
	if provider.request.Operation != userdata.OpListClips || len(listed["items"].([]any)) != 1 {
		t.Fatalf("clips were not listed: %#v", listed)
	}
	provider.result = userdata.Result{}
	empty := performJSONRequest(t, routes, http.MethodGet, "/api/v1/clips", nil, http.StatusOK)
	if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("an empty list must be [], not null: %#v", empty)
	}

	performJSONRequest(t, routes, http.MethodDelete, withGeneration("/api/v1/clips/clip-1"), nil, http.StatusNoContent)
	if provider.request.Operation != userdata.OpDeleteClip || provider.request.ClipID != "clip-1" ||
		provider.request.ClearGeneration == nil {
		t.Fatalf("delete_clip was forwarded wrongly: %#v", provider.request)
	}
}

// A clip names a scene, so a write naming a scene the caller cannot list is
// refused as a missing scene before the plugin. A body that is not a clip is a
// 400; the clip's bounds are the catalog's (internal/userdata).
func TestClipWritesNameAnInScopeScene(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	missing := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-1"),
		map[string]any{"sceneId": "scene-missing", "startMs": 0, "endMs": 1000, "name": "n"}, http.StatusNotFound)
	if apiErrorCode(missing) != "scene_not_found" || provider.request.Operation != "" {
		t.Fatalf("a missing scene must be refused before the plugin: %#v %#v", missing, provider.request)
	}
	if body := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-1"),
		map[string]any{"sceneId": scene.ID, "startMs": "0", "endMs": 1000, "name": "n"},
		http.StatusBadRequest); apiErrorCode(body) != "invalid_request" || provider.request.Operation != "" {
		t.Fatalf("a body that is not a clip: %#v", body)
	}
}

// A clip write is a checked write: without its generation it is refused
// before the plugin, and so is one made for another account.
func TestClipWritesNeedTheirGenerationAndAccount(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	body := map[string]any{"sceneId": scene.ID, "startMs": 0, "endMs": 1000, "name": "n"}
	for _, operation := range []struct{ method, path string }{
		{http.MethodPut, "/api/v1/clips/clip-1"},
		{http.MethodDelete, "/api/v1/clips/clip-1"},
	} {
		performJSONRequest(t, routes, operation.method, operation.path, body, http.StatusPreconditionRequired)
		performJSONRequest(t, routes, operation.method,
			withGeneration(operation.path)+"&expectedAccount="+accountOf("oidc\x00https://issuer.example\x00bob"),
			body, http.StatusConflict)
	}
	if provider.request.Operation != "" {
		t.Fatalf("a refused write reached the plugin: %#v", provider.request)
	}
}

func TestClipsUnavailableAndUpgrade(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	body := map[string]any{"sceneId": scene.ID, "startMs": 0, "endMs": 1000, "name": "n"}
	operations := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/clips", nil},
		{http.MethodPut, withGeneration("/api/v1/clips/clip-1"), body},
		{http.MethodDelete, withGeneration("/api/v1/clips/clip-1"), nil},
	}
	withoutProvider := accountCollectionsHandler(t, database, nil, alicePrincipal, true)
	outdated := accountCollectionsHandler(t, database, &userDataForwarder{err: userdata.ErrUpgradeRequired}, alicePrincipal, true)
	device := accountCollectionsHandler(t, database, &userDataForwarder{}, httpapi.Principal{Kind: httpapi.PrincipalDeviceToken,
		Subject: "device-1", Scopes: []string{"catalog:read"}}, true)
	for _, operation := range operations {
		if body := performJSONRequest(t, withoutProvider, operation.method, operation.path, operation.body,
			http.StatusServiceUnavailable); apiErrorCode(body) != "user_data_unavailable" {
			t.Fatalf("%s %s without a provider: %#v", operation.method, operation.path, body)
		}
		if body := performJSONRequest(t, outdated, operation.method, operation.path, operation.body,
			http.StatusServiceUnavailable); apiErrorCode(body) != "user_data_upgrade_required" {
			t.Fatalf("%s %s with a provider older than home-rails.v8: %#v", operation.method, operation.path, body)
		}
		performJSONRequest(t, device, operation.method, operation.path, operation.body, http.StatusForbidden)
		request := httptest.NewRequest(operation.method, operation.path, strings.NewReader("{}"))
		request.Header.Set("Velvet-API-Version", "v2")
		response := httptest.NewRecorder()
		withoutProvider.ServeHTTP(response, request)
		if response.Code != http.StatusUpgradeRequired {
			t.Fatalf("%s %s must negotiate the API version, got %d", operation.method, operation.path, response.Code)
		}
	}
}

// When scene A is merged into scene B, A's clips follow it: Core answers a
// clip the plugin stored under A under B, so B's page lists it, and a rename
// sends it back under B. A clip on a scene that no longer exists is left out.
func TestClipsFollowASceneIdentityMerge(t *testing.T) {
	database, library, survivor := createHTTPCatalogFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID,
		SourceID: mustSourceID(t, database, library.ID), RelativePath: "merged.mp4", SHA256: strings.Repeat("e", 64),
		Size: 43, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	var blobID string
	for _, location := range locations {
		if location.RelativePath == "merged.mp4" {
			blobID = location.BlobID
		}
	}
	mergedGraph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Merged scene", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: blobID, Label: "Original", Container: "mp4",
					VideoCodec: "hevc", AudioCodec: "ac3", Width: 1920, Height: 1080, Bitrate: 8_000_000, DurationMS: 60_000}},
			}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	merged := mergedGraph.Scene
	identity := []storage.CreateExternalAliasParams{{Namespace: "stashdb", ExternalID: "shared-identity"}}
	if _, err := database.UpdateScene(ctx, survivor.ID, storage.UpdateSceneParams{Title: survivor.Title, Aliases: &identity}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateScene(ctx, merged.ID, storage.UpdateSceneParams{Title: merged.Title, Aliases: &identity}); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	onMerged := userdata.Clip{ID: "clip-a", SceneID: merged.ID, StartMS: 1000, EndMS: 2000, Name: "Saved on A", CreatedAt: at, UpdatedAt: at}
	onSurvivor := userdata.Clip{ID: "clip-b", SceneID: survivor.ID, StartMS: 3000, EndMS: 4000, Name: "Saved on B", CreatedAt: at, UpdatedAt: at}
	gone := userdata.Clip{ID: "clip-c", SceneID: "scene-deleted", StartMS: 0, EndMS: 1, Name: "Gone", CreatedAt: at, UpdatedAt: at}
	provider := &userDataForwarder{result: userdata.Result{Clips: []userdata.Clip{onMerged, onSurvivor, gone}}}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	listed := performJSONRequest(t, routes, http.MethodGet, "/api/v1/clips", nil, http.StatusOK)
	encoded, _ := json.Marshal(listed["items"])
	var items []userdata.Clip
	if err := json.Unmarshal(encoded, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "clip-a" || items[0].SceneID != survivor.ID || items[1].SceneID != survivor.ID {
		t.Fatalf("A's clip must follow it to B, and a gone scene's clip is left out: %#v", items)
	}

	// The rename the client sends back names B, which is in scope; the plugin
	// then stores the clip under B.
	renamed := onMerged
	renamed.SceneID, renamed.Name = survivor.ID, "Renamed"
	provider.result = userdata.Result{Clip: &renamed}
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-a"),
		map[string]any{"sceneId": survivor.ID, "startMs": 1000, "endMs": 2000, "name": "Renamed"}, http.StatusOK)
	if provider.request.Clip == nil || provider.request.Clip.SceneID != survivor.ID {
		t.Fatalf("the rename re-keys the clip to B: %#v", provider.request.Clip)
	}
	// A client still holding A (an older answer) may also write it: A is a
	// redirect in the same library, so it is in scope, and the answer names B.
	stillA := onMerged
	provider.result = userdata.Result{Clip: &stillA}
	answer := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-a"),
		map[string]any{"sceneId": merged.ID, "startMs": 1000, "endMs": 2000, "name": "Saved on A"}, http.StatusOK)
	if answer["sceneId"] != survivor.ID {
		t.Fatalf("a put answer names the canonical scene: %#v", answer)
	}
}

func mustSourceID(t *testing.T, database *storage.Database, libraryID string) string {
	t.Helper()
	locations, err := database.ListFileLocations(context.Background(), libraryID)
	if err != nil || len(locations) == 0 {
		t.Fatalf("the fixture library has a source: %v", err)
	}
	return locations[0].SourceID
}
