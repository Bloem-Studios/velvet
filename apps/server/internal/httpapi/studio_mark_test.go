package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestStudioMarkFlowsThroughTheAPI covers the API: a studio's
// ready square mark is answered as markUrl and markTone beside its logo's
// artworkUrl wherever the logo is (the entity, the studio directory and the
// summary directory), absent for a studio without one; the mark role reads
// like any artwork; and only an administrator may reject a studio's cut
// emblem and undo it, cropRejected saying so. One database; about a second.
func TestStudioMarkFlowsThroughTheAPI(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Provider marks", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	blob := func(index int) string {
		t.Helper()
		digest := sha256.Sum256([]byte(fmt.Sprintf("studio mark %d", index)))
		path := fmt.Sprintf("marks/mark-%d.png", index)
		if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: path, SHA256: hex.EncodeToString(digest[:]), Size: int64(10 + index),
			ModifiedAt: time.Now().UTC(), ObservedAt: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
		locations, err := database.ListFileLocations(ctx, library.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, location := range locations {
			if location.RelativePath == path {
				return location.BlobID
			}
		}
		t.Fatal("mark blob was not inventoried")
		return ""
	}
	bind := func(studio storage.CatalogEntity, index int, role storage.ArtworkRole, tone string) string {
		t.Helper()
		params, recipe := storage.ProviderStudioLogoThumbnail(false), storage.ProviderStudioLogoRecipeVersion
		if role == storage.ArtworkRoleMark {
			params, recipe = storage.ProviderStudioMarkThumbnail(false), storage.ProviderStudioMarkRecipeVersion
		}
		image := blob(index)
		asset, _, _, err := database.RequestThumbnail(ctx, library.ID, image, string(role)+"-"+image, params)
		if err != nil {
			t.Fatal(err)
		}
		work, err := database.ClaimGeneratedAsset(ctx, asset.ID, asset.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.CompleteGeneratedAssetWithImageTone(ctx, asset.ID, asset.JobID, work.StorageKey,
			strings.Repeat("d", 64), 10, tone); err != nil {
			t.Fatal(err)
		}
		if _, err := database.BindAutomaticArtwork(ctx, storage.ArtworkRecipe{LibraryID: library.ID,
			TargetKind: storage.ArtworkTargetStudio, TargetID: studio.ID, Role: string(role), Version: recipe,
			PriorityKey: "stashdb/" + image}, asset.ID, "system:metadata-provider"); err != nil {
			t.Fatal(err)
		}
		return asset.ID
	}
	newStudio := func(name string) storage.CatalogEntity {
		t.Helper()
		studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityStudio, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return studio
	}
	marked := newStudio("With a mark")
	logoID := bind(marked, 1, storage.ArtworkRoleLogo, storage.ImageToneLight)
	markID := bind(marked, 2, storage.ArtworkRoleMark, storage.ImageToneDark)
	plain := newStudio("Logo only")
	bind(plain, 3, storage.ArtworkRoleLogo, storage.ImageToneLight)

	handler := func(roles []string) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "mark-person", Roles: roles}},
			Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database), Artwork: database,
		}).Routes()
	}
	routes := handler([]string{"admin"})
	base := "/api/v1/libraries/" + library.ID
	markURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + markID + "/content"
	logoURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + logoID + "/content"
	check := func(where string, item map[string]any, wantMark bool) {
		t.Helper()
		if wantMark {
			if item["markUrl"] != markURL || item["markTone"] != "dark" || item["artworkUrl"] != logoURL {
				t.Fatalf("%s = %v; want the logo and, beside it, the dark mark", where, item)
			}
			return
		}
		if _, present := item["markUrl"]; present {
			t.Fatalf("%s = %v; want no markUrl", where, item)
		}
		if _, present := item["markTone"]; present {
			t.Fatalf("%s = %v; want no markTone", where, item)
		}
	}
	for _, path := range []string{"/entity-directory?kind=studio", "/entity-directory/summary?kind=studio"} {
		response := performJSONRequest(t, routes, http.MethodGet, base+path, nil, http.StatusOK)
		for _, raw := range response["items"].([]any) {
			item := raw.(map[string]any)
			check(path+" "+item["name"].(string), item, item["name"] == marked.Name)
		}
	}
	entity := performJSONRequest(t, routes, http.MethodGet, base+"/entities/"+marked.ID, nil, http.StatusOK)
	check("entity", entity["entity"].(map[string]any), true)
	entity = performJSONRequest(t, routes, http.MethodGet, base+"/entities/"+plain.ID, nil, http.StatusOK)
	check("logo-only entity", entity["entity"].(map[string]any), false)

	mark := performJSONRequest(t, routes, http.MethodGet, base+"/artwork/studio/"+marked.ID+"/mark", nil, http.StatusOK)
	if mark["role"] != "mark" || mark["url"] != markURL || mark["tone"] != "dark" {
		t.Fatalf("mark artwork = %v", mark)
	}
	if _, present := mark["cropRejected"]; present {
		t.Fatalf("mark artwork before a rejection = %v; want no cropRejected", mark)
	}

	rejection := base + "/artwork/studio/" + plain.ID + "/mark/crop-rejection"
	performJSONRequest(t, handler(nil), http.MethodPut, rejection, nil, http.StatusForbidden)
	rejected := performJSONRequest(t, routes, http.MethodPut, rejection, nil, http.StatusOK)
	if rejected["cropRejected"] != true || rejected["status"] != "missing" {
		t.Fatalf("rejected mark = %v", rejected)
	}
	read := performJSONRequest(t, routes, http.MethodGet, base+"/artwork/studio/"+plain.ID+"/mark", nil, http.StatusOK)
	if read["cropRejected"] != true {
		t.Fatalf("mark read after a rejection = %v; want cropRejected", read)
	}
	performJSONRequest(t, handler(nil), http.MethodDelete, rejection, nil, http.StatusForbidden)
	undone := performJSONRequest(t, routes, http.MethodDelete, rejection, nil, http.StatusOK)
	if _, present := undone["cropRejected"]; present {
		t.Fatalf("undone mark = %v; want no cropRejected", undone)
	}
	performJSONRequest(t, routes, http.MethodPut,
		base+"/artwork/studio/00000000-0000-4000-8000-0000000000ff/mark/crop-rejection", nil, http.StatusNotFound)
}
