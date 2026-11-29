package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestSceneIDsFilterIgnoresOtherBrowseFilters(t *testing.T) {
	database, library, sceneA := createHTTPCatalogFixture(t)
	sceneB := createHTTPCatalogScene(t, database, library, "other")
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Scenes: database,
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "alice-sub", Roles: []string{"user"},
		}},
	})
	routes := handler.Routes()
	listed := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?ids="+sceneA.ID+","+sceneB.ID+"&q=ZZZNOMATCH", nil, http.StatusOK)
	ids := sceneListIDs(listed)
	if len(ids) != 2 || listed["nextCursor"] != nil {
		t.Fatalf("ids filter should return both scenes and ignore q: %#v", listed)
	}
	if !containsAll(ids, sceneA.ID, sceneB.ID) {
		t.Fatalf("ids filter omitted a requested scene: %#v", listed)
	}
	limited := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?limit=1&ids="+sceneA.ID+","+sceneB.ID, nil, http.StatusOK)
	if len(sceneListIDs(limited)) != 1 || limited["nextCursor"] != nil {
		t.Fatalf("ids filter must not paginate: %#v", limited)
	}
	invalid := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?ids=not-a-uuid", nil, http.StatusBadRequest)
	if apiErrorCode(invalid) != "invalid_request" {
		t.Fatalf("invalid id should be 400 invalid_request: %#v", invalid)
	}
	tooMany := ""
	for index := 0; index < 51; index++ {
		if index > 0 {
			tooMany += ","
		}
		tooMany += fmt.Sprintf("00000000-0000-4000-8000-%012d", index)
	}
	performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?ids="+tooMany, nil, http.StatusBadRequest)
}

func createHTTPCatalogScene(t *testing.T, database *storage.Database, library storage.Library, name string) storage.Scene {
	t.Helper()
	ctx := context.Background()
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{
		LibraryID: library.ID, Name: name + " source", Kind: storage.LibrarySourceKindFilesystem,
		Locator: filepath.Join(t.TempDir(), name), Enabled: true,
	})
	if err != nil {
		t.Fatalf("create catalog scene source: %v", err)
	}
	now := time.Now().UTC()
	digest := sha256.Sum256([]byte(library.ID + "/" + name))
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{
		LibraryID: library.ID, SourceID: source.ID, RelativePath: name + ".mp4",
		SHA256: hex.EncodeToString(digest[:]), Size: 42, ModifiedAt: now, ObservedAt: now,
	}}); err != nil {
		t.Fatalf("commit catalog scene blob: %v", err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) == 0 {
		t.Fatalf("list catalog scene blob: %#v %v", locations, err)
	}
	blobID := locations[len(locations)-1].BlobID
	for _, location := range locations {
		if location.SourceID == source.ID {
			blobID = location.BlobID
		}
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: name + " scene", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: blobID, Label: "Original",
					DurationMS: 60_000}},
			}}}},
	})
	if err != nil {
		t.Fatalf("create catalog scene: %v", err)
	}
	return graph.Scene
}

func sceneListIDs(page map[string]any) []string {
	items, _ := page["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id, _ := item.(map[string]any)["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func containsAll(ids []string, want ...string) bool {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	for _, id := range want {
		if !set[id] {
			return false
		}
	}
	return true
}

func apiErrorCode(body map[string]any) string {
	errObj, _ := body["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	return code
}
