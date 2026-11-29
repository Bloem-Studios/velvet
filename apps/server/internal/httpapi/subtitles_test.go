package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/subtitles"
)

func TestLocalSubtitleAttachmentIsReadableAsVTTAndRemovable(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	assets, err := assetstore.New(context.Background(), t.TempDir(), assetstore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: database, LibrarySources: database, ManagedAssets: assets, Subtitles: subtitles.New(database, assets),
		Identity: &identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "subtitle-admin", Roles: []string{"admin"}}}, Audit: database})
	routes := handler.Routes()
	path := "/api/v1/libraries/" + library.ID + "/scenes/" + scene.ID + "/subtitles"
	before := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	if len(before["items"].([]any)) != 0 {
		t.Fatal(before)
	}
	srt := "1\n00:00:01,000 --> 00:00:03,500\nA local caption\n"
	uploaded := performJSONRequest(t, routes, http.MethodPost, path, map[string]any{"filename": "English.srt", "label": "English", "language": "en", "content": srt}, http.StatusCreated)
	id := uploaded["id"].(string)
	if uploaded["language"] != "en" || strings.Contains(uploaded["url"].(string), "/data/") {
		t.Fatal(uploaded)
	}
	read := httptest.NewRecorder()
	routes.ServeHTTP(read, httptest.NewRequest(http.MethodGet, uploaded["url"].(string), nil))
	if read.Code != 200 || !strings.HasPrefix(read.Header().Get("Content-Type"), "text/vtt") || !strings.Contains(read.Body.String(), "00:00:01.000 --> 00:00:03.500") || !strings.Contains(read.Body.String(), "A local caption") {
		t.Fatalf("caption delivery: %d %s", read.Code, read.Body.String())
	}
	// Re-attaching identical text and language keeps one stable caption identity.
	duplicate := performJSONRequest(t, routes, http.MethodPost, path, map[string]any{"filename": "Again.srt", "language": "en", "content": srt}, http.StatusCreated)
	if duplicate["id"] != id {
		t.Fatal("duplicate attachment identity changed", duplicate)
	}
	// Shared provider identity merges retain captions and existing managed URLs.
	canonical, err := database.CreateCanonicalSceneGraph(context.Background(), storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID, Title: "Canonical", Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear", FlatViewMode: "native", StereoLayout: "mono", EyeOrder: "not_applicable", Renditions: []storage.CreateRenditionParams{{BlobID: sceneBlobID(t, database, scene.ID), Label: "source", Container: "mp4", VideoCodec: "h264", Width: 1280, Height: 720}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	canonicalPath := "/api/v1/libraries/" + library.ID + "/scenes/" + canonical.Scene.ID + "/subtitles"
	performJSONRequest(t, routes, http.MethodPost, canonicalPath, map[string]any{"filename": "Different.srt", "language": "en", "content": "1\n00:00:04,000 --> 00:00:05,000\nAnother caption\n"}, http.StatusCreated)
	performJSONRequest(t, routes, http.MethodPost, path, map[string]any{"filename": "Duplicate.srt", "language": "en", "content": "1\n00:00:04,000 --> 00:00:05,000\nAnother caption\n"}, http.StatusCreated)
	aliases := []storage.CreateExternalAliasParams{{Namespace: "stashdb", ExternalID: "caption-merge"}}
	for _, target := range []string{canonical.Scene.ID, scene.ID} {
		if _, err := database.UpdateScene(context.Background(), target, storage.UpdateSceneParams{Title: "Merged scene", Actor: "operator", Aliases: &aliases}); err != nil {
			t.Fatal(err)
		}
	}
	merged := performJSONRequest(t, routes, http.MethodGet, canonicalPath, nil, http.StatusOK)
	if len(merged["items"].([]any)) != 2 {
		t.Fatal("identity merge lost captions", merged)
	}
	read = httptest.NewRecorder()
	routes.ServeHTTP(read, httptest.NewRequest(http.MethodGet, uploaded["url"].(string), nil))
	if read.Code != 200 {
		t.Fatal("identity merge broke caption URL", read.Code)
	}
	// Keep the remaining attachment lifecycle assertions focused on the original track.
	for _, item := range merged["items"].([]any) {
		track := item.(map[string]any)
		if track["id"] != id {
			performJSONRequest(t, routes, http.MethodDelete, canonicalPath+"/"+track["id"].(string), nil, http.StatusNoContent)
		}
	}
	viewer := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: database, Subtitles: subtitles.New(database, assets), Audit: database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}}).Routes()
	performJSONRequest(t, viewer, http.MethodGet, path, nil, http.StatusOK)
	performJSONRequest(t, viewer, http.MethodPost, path, map[string]any{"filename": "English.srt", "content": srt}, http.StatusForbidden)
	performJSONRequest(t, viewer, http.MethodDelete, path+"/"+id, nil, http.StatusForbidden)
	wrongLibrary := strings.Replace(uploaded["url"].(string), library.ID, "00000000-0000-4000-8000-000000000002", 1)
	performJSONRequest(t, routes, http.MethodGet, wrongLibrary, nil, http.StatusNotFound)
	listed := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	if len(listed["items"].([]any)) != 1 {
		t.Fatal(listed)
	}
	performJSONRequest(t, routes, http.MethodDelete, path+"/"+id, nil, http.StatusNoContent)
	read = httptest.NewRecorder()
	routes.ServeHTTP(read, httptest.NewRequest(http.MethodGet, uploaded["url"].(string), nil))
	if read.Code != 404 {
		t.Fatalf("removed caption still readable:%d", read.Code)
	}
	// Invalid uploads must not leave a track in the catalog.
	for _, bad := range []map[string]any{
		{"filename": "bad.srt", "content": "1\n00:00:04,000 --> 00:00:02,000\nbackwards", "language": "en", "label": "Bad"},
		{"filename": "file.html", "content": "<script>bad</script>", "language": "en", "label": "Bad"},
	} {
		performJSONRequest(t, routes, http.MethodPost, path, bad, http.StatusBadRequest)
	}
	final := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	b, _ := json.Marshal(final["items"])
	if string(b) != "[]" {
		t.Fatal(string(b))
	}
}
