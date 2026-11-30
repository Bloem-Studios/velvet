package storage

import (
	"context"
	"testing"
)

// Bloem: a scene has a cover and, separately, a backdrop (the wide art a movie
// page puts behind its poster).
func TestSceneBackdropRoleIsValid(t *testing.T) {
	if !validArtworkRole(ArtworkTargetScene, "backdrop") {
		t.Fatal("scene backdrop role is not valid")
	}
	if !validArtworkRole(ArtworkTargetScene, "cover") {
		t.Fatal("scene cover role stopped being valid")
	}
	for _, kind := range []ArtworkTargetKind{ArtworkTargetImage, ArtworkTargetGallery, ArtworkTargetMarker,
		ArtworkTargetPerformer, ArtworkTargetStudio} {
		if validArtworkRole(kind, "backdrop") {
			t.Fatalf("%s accepts a backdrop role", kind)
		}
	}
	if validArtworkRole(ArtworkTargetScene, "poster") {
		t.Fatal("scene accepts an unknown role")
	}
}

func TestSceneBackdropUploadIsStoredAlongsideCover(t *testing.T) {
	ctx := context.Background()
	fixture := newPersonCoverFixture(t, ctx)
	coverID := fixture.chosen(t, ctx, ManualArtworkRecipeVersion)

	backdropRecipe := fixture.scene
	backdropRecipe.Role, backdropRecipe.Version = string(ArtworkRoleBackdrop), ManualArtworkRecipeVersion
	missing, err := fixture.database.GetArtwork(ctx, fixture.library, ArtworkTargetScene, fixture.scene.TargetID, "backdrop")
	if err != nil {
		t.Fatal(err)
	}
	if missing.Status != "missing" {
		t.Fatalf("backdrop before upload = %#v, want missing", missing)
	}

	backdrop := fixture.still(t, ctx, ManualArtworkRecipeVersion)
	fixture.complete(t, ctx, backdrop)
	if _, err := fixture.database.BindArtwork(ctx, backdropRecipe, backdrop.ID, "person"); err != nil {
		t.Fatalf("bind backdrop: %v", err)
	}

	cover := fixture.cover(t, ctx)
	if cover.AssetID != coverID || cover.Role != "cover" || cover.Status != "ready" {
		t.Fatalf("cover changed by backdrop: %#v, want asset %s", cover, coverID)
	}
	got, err := fixture.database.GetArtwork(ctx, fixture.library, ArtworkTargetScene, fixture.scene.TargetID, "backdrop")
	if err != nil {
		t.Fatal(err)
	}
	if got.AssetID != backdrop.ID || got.Role != "backdrop" || got.Status != "ready" || got.AssetID == cover.AssetID {
		t.Fatalf("backdrop read = %#v, want its own asset %s", got, backdrop.ID)
	}

	// Replacing the backdrop leaves the cover alone.
	second := fixture.still(t, ctx, ManualArtworkRecipeVersion)
	fixture.complete(t, ctx, second)
	if _, err := fixture.database.BindArtwork(ctx, backdropRecipe, second.ID, "person"); err != nil {
		t.Fatal(err)
	}
	if cover = fixture.cover(t, ctx); cover.AssetID != coverID {
		t.Fatalf("cover replaced by second backdrop: %#v", cover)
	}

	// A backdrop is never made from a video frame the way a cover is.
	if _, err := fixture.database.ResolveArtworkRecipe(ctx, fixture.library, ArtworkTargetScene,
		fixture.scene.TargetID, "backdrop"); err == nil {
		t.Fatal("a backdrop was resolved as generated artwork")
	}
}
