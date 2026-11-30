package httpapi_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// holdSceneCovers enables a stash-box provider that can supply scene covers,
// so the frame-cover gate holds the library's scenes until it has tried
// them.
func holdSceneCovers(t *testing.T, database *storage.Database, libraryID string) string {
	t.Helper()
	ctx := context.Background()
	created, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: libraryID,
		Key: "stashdb", Name: "StashDB", Version: "stash-box-v1", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataStashBoxPluginID, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stashdb.example/graphql", HostApprovals: []string{"stashdb.example"},
		ImageHosts: []string{"images.stashdb.example"}, AllowedFields: []string{"external_alias", "scene_image_set"},
		RequestBudget: 25})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateMetadataProviderPolicy(ctx, created.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, AutoGalleryPull: true, SearchExisting: true,
		ContentProfile: storage.MetadataContentProfileAdult}, "admin"); err != nil {
		t.Fatal(err)
	}
	return created.ID
}

// spriteSheet is a 4x2 sheet of 160x90 tiles, one every 10 s of the
// fixture's 60 s video: only the tile at 20 s is a usable picture; the rest
// are black, flat gray, or past the end.
func spriteSheet(t *testing.T) []byte {
	t.Helper()
	sheet := image.NewRGBA(image.Rect(0, 0, 640, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 640; x++ {
			sheet.Set(x, y, color.RGBA{4, 4, 4, 255})
		}
	}
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			// Tile 2 (20 s): fine detail in varied hues. Tile 3 (30 s): flat gray.
			detail := uint8((x*37 + y*91 + (x*y)%53) % 70)
			sheet.Set(320+x, y, color.RGBA{60 + detail, 120 + detail/2, 180 - detail, 255})
			if x < 80 {
				sheet.Set(320+x, y, color.RGBA{170 + detail/2, 90 + detail, 70, 255})
			}
			sheet.Set(480+x, y, color.RGBA{96, 96, 96, 255})
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, sheet, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

// While the gate holds a scene's cover, the scene
// API says so with one field, artworkWaiting. Without a sprite it has no
// backup URL (a neutral placeholder) and nothing is queued; with a ready
// sprite it names the backup still, a tile cut from the sprite and never
// bound as the cover; once a cover lands the field is gone and the cover
// shows.
func TestTheSceneAPIShowsABackupStillOnlyWhileTheCoverIsHeld(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	holdSceneCovers(t, database, library.ID)
	root := t.TempDir()
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "viewer", Roles: []string{"admin"}}},
		Scenes: database, Catalog: catalogread.New(database), ImageGalleries: database, GeneratedAssetRoot: root,
	})
	routes := handler.Routes()
	detail := func() map[string]any {
		t.Helper()
		return performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	}
	card := func() map[string]any {
		t.Helper()
		return performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/scenes?limit=10", nil,
			http.StatusOK)["items"].([]any)[0].(map[string]any)
	}
	jobs := func() int {
		t.Helper()
		listed, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(listed)
	}
	queued := jobs()

	// Held, no sprite: the placeholder, and nothing queued.
	for name, read := range map[string]func() map[string]any{"detail": detail, "card": card} {
		waiting, ok := read()["artworkWaiting"].(map[string]any)
		if !ok || waiting["backupUrl"] != "" {
			t.Fatalf("%s artworkWaiting without a sprite = %#v; want a placeholder", name, read()["artworkWaiting"])
		}
	}
	if after := jobs(); after != queued {
		t.Fatalf("reading a held scene without a sprite queued %d jobs", after-queued)
	}

	// A ready sprite: the backup still is cut from it.
	rendition := detail()["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	sprite, job, _, err := database.RequestSeekAsset(ctx, library.ID, rendition["blob"].(map[string]any)["id"].(string),
		"cover-sprite", storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: rendition["id"].(string),
			Width: 160, Height: 90, IntervalMS: 10_000, Columns: 4, Rows: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, sprite.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.StartGeneratedAssetAttempt(ctx, sprite.ID, job.ID, "software", "software:default:sprite:unprobed"); err != nil {
		t.Fatal(err)
	}
	sheet := spriteSheet(t)
	if err := os.WriteFile(filepath.Join(root, sprite.ID+".jpg"), sheet, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteGeneratedAsset(ctx, sprite.ID, job.ID, sprite.ID+".jpg", strings.Repeat("b", 64),
		int64(len(sheet))); err != nil {
		t.Fatal(err)
	}
	wantURL := "/api/v1/libraries/" + library.ID + "/generated-assets/" + sprite.ID + "/backup-still?v=" +
		strings.Repeat("b", 64)
	for name, read := range map[string]func() map[string]any{"detail": detail, "card": card} {
		item := read()
		waiting, ok := item["artworkWaiting"].(map[string]any)
		if !ok || waiting["backupUrl"] != wantURL || item["artworkUrl"] != "" {
			t.Fatalf("%s with a ready sprite = artworkWaiting %#v, artworkUrl %q; want the backup still %q", name,
				item["artworkWaiting"], item["artworkUrl"], wantURL)
		}
	}
	queued = jobs()
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, wantURL, nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("backup still = %d %q %q", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
	still, err := jpeg.Decode(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	// The tile at 20 s, the only usable one: 160x90, and blue-green on its
	// right half, as drawn.
	if still.Bounds().Dx() != 160 || still.Bounds().Dy() != 90 {
		t.Fatalf("backup still is %v; want the 160x90 tile", still.Bounds())
	}
	if r, _, b, _ := still.At(120, 45).RGBA(); b <= r {
		t.Fatalf("backup still is not the tile at 20 s: pixel %v", still.At(120, 45))
	}
	if after := jobs(); after != queued {
		t.Fatalf("serving the backup still queued %d jobs", after-queued)
	}
	cover, err := database.GetArtwork(ctx, library.ID, storage.ArtworkTargetScene, scene.ID, "cover")
	if err != nil || cover.AssetID != "" {
		t.Fatalf("cover after the backup still = %+v, %v; want none bound", cover, err)
	}

	// A cover lands: the field is gone and the cover shows.
	recipe, err := database.ResolveArtworkRecipe(ctx, library.ID, storage.ArtworkTargetScene, scene.ID,
		string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	chosen, chosenJob, _, err := database.RequestThumbnail(ctx, library.ID, recipe.BlobID, "cover-cover",
		storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: recipe.TimestampMS,
			RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.BindArtwork(ctx, recipe, chosen.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, chosen.ID, chosenJob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteGeneratedAsset(ctx, chosen.ID, chosenJob.ID, chosen.ID+".jpg",
		strings.Repeat("c", 64), 1); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() map[string]any{"detail": detail, "card": card} {
		item := read()
		if _, waiting := item["artworkWaiting"]; waiting || item["artworkState"] != "ready" ||
			!strings.HasSuffix(item["artworkUrl"].(string), "/generated-assets/"+chosen.ID+"/content") {
			t.Fatalf("%s once the cover landed = artworkWaiting %#v, %q %q; want the cover", name,
				item["artworkWaiting"], item["artworkState"], item["artworkUrl"])
		}
	}
}

// A backup still asked for a sprite whose file is
// gone is not found, and nothing is queued: no repair, no video decode.
func TestABackupStillOfALostSpriteQueuesNothing(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	holdSceneCovers(t, database, library.ID)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "viewer", Roles: []string{"admin"}}},
		Scenes: database, Catalog: catalogread.New(database), ImageGalleries: database, GeneratedAssetRoot: t.TempDir(),
	})
	routes := handler.Routes()
	canonical := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	rendition := canonical["editions"].([]any)[0].(map[string]any)["presentations"].([]any)[0].(map[string]any)["renditions"].([]any)[0].(map[string]any)
	sprite, job, _, err := database.RequestSeekAsset(ctx, library.ID, rendition["blob"].(map[string]any)["id"].(string),
		"cover-lost-sprite", storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: rendition["id"].(string),
			Width: 160, Height: 90, IntervalMS: 10_000, Columns: 4, Rows: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, sprite.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	// Complete, but its file is never written: the file is lost.
	if _, err := database.CompleteGeneratedAsset(ctx, sprite.ID, job.ID, sprite.ID+".jpg", strings.Repeat("d", 64), 1); err != nil {
		t.Fatal(err)
	}
	before, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/libraries/"+library.ID+
		"/generated-assets/"+sprite.ID+"/backup-still?v="+strings.Repeat("d", 64), nil))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"asset_not_found"`) {
		t.Fatalf("backup still of a lost sprite = %d %q; want not found", response.Code, response.Body.String())
	}
	after, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Limit: 100})
	if err != nil || len(after) != len(before) {
		t.Fatalf("jobs after the backup still of a lost sprite = %d, %v; want %d, nothing queued", len(after), err,
			len(before))
	}
	if asset, err := database.GetGeneratedAsset(ctx, library.ID, sprite.ID); err != nil ||
		asset.Status != string(storage.GeneratedAssetReady) {
		t.Fatalf("sprite after the backup still = %+v, %v; want it left as it was", asset, err)
	}
}

// A person's choice always wins, even while it is
// being extracted, and turning the holding provider off releases the hold:
// either way the scene stops waiting and shows no backup still.
func TestAPersonsChoiceOrTurningTheProviderOffEndsTheBackupStill(t *testing.T) {
	ctx := context.Background()
	waiting := func(t *testing.T, routes http.Handler, sceneID string) bool {
		t.Helper()
		_, held := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+sceneID, nil,
			http.StatusOK)["artworkWaiting"]
		return held
	}
	setup := func(t *testing.T) (*storage.Database, storage.Library, storage.Scene, string, http.Handler) {
		database, library, scene := createHTTPCatalogFixture(t)
		providerID := holdSceneCovers(t, database, library.ID)
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "viewer", Roles: []string{"admin"}}},
			Scenes: database, Catalog: catalogread.New(database), ImageGalleries: database,
			GeneratedAssetRoot: t.TempDir(),
		})
		routes := handler.Routes()
		if !waiting(t, routes, scene.ID) {
			t.Fatal("the scene is not held to begin with")
		}
		return database, library, scene, providerID, routes
	}
	t.Run("a person's choice", func(t *testing.T) {
		database, library, scene, _, routes := setup(t)
		recipe, err := database.ResolveArtworkRecipe(ctx, library.ID, storage.ArtworkTargetScene, scene.ID,
			string(storage.ArtworkRoleCover))
		if err != nil {
			t.Fatal(err)
		}
		chosen, _, _, err := database.RequestThumbnail(ctx, library.ID, recipe.BlobID, "cover-chosen",
			storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: 30_000,
				RecipeVersion: recipe.Version})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.BindArtwork(ctx, recipe, chosen.ID, "person"); err != nil {
			t.Fatal(err)
		}
		if waiting(t, routes, scene.ID) {
			t.Fatal("a scene whose person-chosen cover is being extracted still shows a backup still")
		}
	})
	t.Run("turning the provider off", func(t *testing.T) {
		database, _, scene, providerID, routes := setup(t)
		if _, err := database.UpdateMetadataProviderPolicy(ctx, providerID, storage.UpdateMetadataProviderPolicyParams{
			OutboundEnabled: false, ContentProfile: storage.MetadataContentProfileAdult},
			"admin"); err != nil {
			t.Fatal(err)
		}
		if waiting(t, routes, scene.ID) {
			t.Fatal("a scene still shows a backup still after its only cover provider was turned off")
		}
	})
}
