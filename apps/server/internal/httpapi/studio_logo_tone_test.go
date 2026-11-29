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

// A transparent studio logo's tone is answered wherever its
// logo URL is: the entity, the studio directory, the summary directory, and
// the artwork with its candidates. A JPEG logo has no tone, and the field is
// absent rather than empty.
func TestStudioLogoToneFlowsThroughTheAPI(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Provider logos", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	logoBlob := func(index int) string {
		t.Helper()
		digest := sha256.Sum256([]byte(fmt.Sprintf("studio logo %d", index)))
		path := fmt.Sprintf("logos/logo-%d.png", index)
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
		t.Fatal("logo blob was not inventoried")
		return ""
	}
	// studioWithLogo binds a ready provider logo; tone is what its PNG job
	// measured, or nil for a JPEG logo.
	studioWithLogo := func(name string, index int, tone *string) storage.CatalogEntity {
		t.Helper()
		studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityStudio, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		blob := logoBlob(index)
		params, recipe := storage.ProviderStudioLogoThumbnail(false), storage.ProviderStudioLogoRecipeVersion
		if tone == nil {
			params = storage.ThumbnailParameters{Width: 640, Height: 640, RecipeVersion: "provider-studio-logo-v1"}
			recipe = "provider-studio-logo-v1"
		}
		asset, _, _, err := database.RequestThumbnail(ctx, library.ID, blob, "logo-"+blob, params)
		if err != nil {
			t.Fatal(err)
		}
		work, err := database.ClaimGeneratedAsset(ctx, asset.ID, asset.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if tone == nil {
			_, err = database.CompleteGeneratedAsset(ctx, asset.ID, asset.JobID, work.StorageKey, strings.Repeat("a", 64), 10)
		} else {
			_, err = database.CompleteGeneratedAssetWithImageTone(ctx, asset.ID, asset.JobID, work.StorageKey,
				strings.Repeat("b", 64), 10, *tone)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.BindAutomaticArtwork(ctx, storage.ArtworkRecipe{LibraryID: library.ID,
			TargetKind: storage.ArtworkTargetStudio, TargetID: studio.ID, Role: "logo", Version: recipe,
			PriorityKey: "stashdb/" + blob}, asset.ID, "system:metadata-provider"); err != nil {
			t.Fatal(err)
		}
		return studio
	}
	dark := storage.ImageToneDark
	darkStudio := studioWithLogo("Dark lettering", 1, &dark)
	jpegStudio := studioWithLogo("Opaque logo", 2, nil)
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "logo-admin", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database), Artwork: database,
	}).Routes()
	base := "/api/v1/libraries/" + library.ID

	toneOf := func(item map[string]any, field string) any {
		t.Helper()
		if url, _ := item["artworkUrl"].(string); field == "artworkTone" && url == "" {
			t.Fatalf("%v has no logo URL", item["name"])
		}
		return item[field]
	}
	byName := func(response map[string]any) map[string]map[string]any {
		t.Helper()
		items := map[string]map[string]any{}
		for _, raw := range response["items"].([]any) {
			item := raw.(map[string]any)
			items[item["name"].(string)] = item
		}
		return items
	}
	for _, path := range []string{"/entity-directory?kind=studio", "/entity-directory/summary?kind=studio"} {
		items := byName(performJSONRequest(t, routes, http.MethodGet, base+path, nil, http.StatusOK))
		if got := toneOf(items["Dark lettering"], "artworkTone"); got != "dark" {
			t.Fatalf("%s dark logo artworkTone = %v", path, got)
		}
		if _, present := items["Opaque logo"]["artworkTone"]; present {
			t.Fatalf("%s JPEG logo has an artworkTone: %v", path, items["Opaque logo"])
		}
	}
	entity := performJSONRequest(t, routes, http.MethodGet, base+"/entities/"+darkStudio.ID, nil, http.StatusOK)
	if got := toneOf(entity["entity"].(map[string]any), "artworkTone"); got != "dark" {
		t.Fatalf("studio entity artworkTone = %v", got)
	}
	jpegEntity := performJSONRequest(t, routes, http.MethodGet, base+"/entities/"+jpegStudio.ID, nil, http.StatusOK)
	if _, present := jpegEntity["entity"].(map[string]any)["artworkTone"]; present {
		t.Fatalf("JPEG studio entity has an artworkTone: %v", jpegEntity["entity"])
	}
	artwork := performJSONRequest(t, routes, http.MethodGet, base+"/artwork/studio/"+darkStudio.ID+"/logo", nil,
		http.StatusOK)
	candidates, _ := artwork["candidates"].([]any)
	if artwork["tone"] != "dark" || len(candidates) != 1 || candidates[0].(map[string]any)["tone"] != "dark" {
		t.Fatalf("dark logo artwork = %v", artwork)
	}
	jpegArtwork := performJSONRequest(t, routes, http.MethodGet, base+"/artwork/studio/"+jpegStudio.ID+"/logo", nil,
		http.StatusOK)
	if _, present := jpegArtwork["tone"]; present {
		t.Fatalf("JPEG logo artwork has a tone: %v", jpegArtwork)
	}
}
