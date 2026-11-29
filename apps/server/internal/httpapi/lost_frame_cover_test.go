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

// Viewing an image never makes a frame.
// A scene's automatic frame cover whose file is lost answers the view with
// "not found", for the client's fallback, and is left for the cover
// precedence: no job, no frame grab.
func TestViewingALostFrameCoverNeverMakesAFrame(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	recipe, err := database.ResolveArtworkRecipe(ctx, library.ID, storage.ArtworkTargetScene, scene.ID,
		string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	cover, job, _, err := database.RequestThumbnail(ctx, library.ID, recipe.BlobID, "presentation-artwork-"+scene.ID,
		storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: recipe.TimestampMS,
			RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.BindArtwork(ctx, recipe, cover.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, cover.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	// Complete, but its file is never written: the file is lost.
	if _, err := database.CompleteGeneratedAsset(ctx, cover.ID, job.ID, cover.ID+".jpg", strings.Repeat("c", 64), 1); err != nil {
		t.Fatal(err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{ImageGalleries: database, GeneratedAssetRoot: t.TempDir(),
		Jobs: service, JobRecords: database, Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}})
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/generated-assets/"+cover.ID+"/content", nil))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"asset_not_found"`) {
		t.Fatalf("view of a lost frame cover = %d %q; want not found, nothing repairing", response.Code,
			response.Body.String())
	}
	after, err := database.GetGeneratedAsset(ctx, library.ID, cover.ID)
	if err != nil || after.Status != string(storage.GeneratedAssetStale) || after.JobID != job.ID {
		t.Fatalf("lost frame cover after the view = %+v, %v; want stale on its old job, no new frame job", after, err)
	}
}

// An automatic cover replaced by a
// person's choice is no longer bound, but its old URL is still a frame of the
// scene's video. Viewing it when its file is lost never extracts the frame
// again: it answers not found, with no new job.
func TestViewingAnOldFrameCoverURLNeverMakesAFrame(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	recipe, err := database.ResolveArtworkRecipe(ctx, library.ID, storage.ArtworkTargetScene, scene.ID,
		string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	old, job, _, err := database.RequestThumbnail(ctx, library.ID, recipe.BlobID, "presentation-artwork-"+scene.ID,
		storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: recipe.TimestampMS,
			RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.BindArtwork(ctx, recipe, old.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, old.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteGeneratedAsset(ctx, old.ID, job.ID, old.ID+".jpg", strings.Repeat("d", 64), 1); err != nil {
		t.Fatal(err)
	}
	chosen, _, _, err := database.RequestThumbnail(ctx, library.ID, recipe.BlobID, "person-frame",
		storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: 4321,
			RecipeVersion: recipe.Version, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.BindArtwork(ctx, recipe, chosen.ID, "person"); err != nil {
		t.Fatal(err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{ImageGalleries: database, GeneratedAssetRoot: t.TempDir(),
		Jobs: service, JobRecords: database, Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}})
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/generated-assets/"+old.ID+"/content", nil))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"asset_not_found"`) {
		t.Fatalf("view of an old frame cover URL = %d %q; want not found, nothing repairing", response.Code,
			response.Body.String())
	}
	if after, err := database.GetGeneratedAsset(ctx, library.ID, old.ID); err != nil || after.JobID != job.ID ||
		after.Status == string(storage.GeneratedAssetPending) {
		t.Fatalf("old frame cover after the view = %+v, %v; want no new frame job", after, err)
	}
}
