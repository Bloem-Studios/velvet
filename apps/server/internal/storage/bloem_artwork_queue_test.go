package storage_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Bloem: the background lane offers provider scene covers first, then bound provider portraits, then
// other background thumbnails, each oldest first; nothing is offered twice.
func TestBloemBackgroundLaneOffersProviderArtworkFirst(t *testing.T) {
	ctx := context.Background()
	fixture := newSeekVideoFixture(t)
	_, blobID, _ := fixture.addVideo(t, "a.mp4", 'a', flatInspection())
	thumbnail := func(key, recipe string) (storage.GeneratedAsset, storage.Job) {
		t.Helper()
		asset, job, _, err := fixture.database.RequestThumbnail(ctx, fixture.library.ID, blobID, key,
			storage.ThumbnailParameters{Width: 640, Height: 360, RecipeVersion: recipe})
		if err != nil {
			t.Fatal(err)
		}
		return asset, job
	}
	_, older := thumbnail("other", "studio-logo-test-v1")
	portraitAsset, portrait := thumbnail("portrait", "provider-portrait-v1")
	person, err := fixture.database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityPerformer, Name: "Someone"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindArtwork(ctx, storage.ArtworkRecipe{LibraryID: fixture.library.ID,
		TargetKind: storage.ArtworkTargetPerformer, TargetID: person.ID, Role: "portrait", Version: "provider-portrait-v1"},
		portraitAsset.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	_, cover := thumbnail("cover", "provider-scene-cover-v1")

	listed, err := fixture.database.ListRunnableGeneratedAssetJobs(ctx, storage.GeneratedAssetJobLaneBackground, 10)
	if err != nil {
		t.Fatal(err)
	}
	position := map[string]int{}
	for index, job := range listed {
		if _, twice := position[job.ID]; twice {
			t.Fatalf("job %s offered twice", job.ID)
		}
		position[job.ID] = index
	}
	for name, job := range map[string]storage.Job{"cover": cover, "portrait": portrait, "older": older} {
		if _, ok := position[job.ID]; !ok {
			t.Fatalf("%s job not listed: %#v", name, listed)
		}
	}
	if !(position[cover.ID] < position[portrait.ID] && position[portrait.ID] < position[older.ID]) {
		t.Fatalf("order cover=%d portrait=%d older=%d, want cover, portrait, then the older thumbnail",
			position[cover.ID], position[portrait.ID], position[older.ID])
	}
	logoAsset, logo := thumbnail("logo", "provider-studio-logo-v2")
	_ = logoAsset
	lane, err := fixture.database.ListBloemProviderArtworkJobs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(lane))
	for index, job := range lane {
		ids[index] = job.ID
	}
	if len(ids) != 3 || ids[0] != cover.ID || ids[1] != portrait.ID || ids[2] != logo.ID {
		t.Fatalf("provider artwork lane = %v, want cover, portrait, logo (and not the older non-provider thumbnail)", ids)
	}
	first, err := fixture.database.ListRunnableGeneratedAssetJobs(ctx, storage.GeneratedAssetJobLaneBackground, 1)
	if err != nil || len(first) != 1 || first[0].ID != cover.ID {
		t.Fatalf("first = %#v %v, want the provider cover", first, err)
	}
}
