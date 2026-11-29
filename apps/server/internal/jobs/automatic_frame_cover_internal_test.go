package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// agentCover binds a ready metadata agent's cover to the scene of open, as a
// provider image pull does, and returns its asset.
func (fixture sceneOpenAssetFixture) agentCover(t *testing.T, open SceneOpenAssetRequest,
	priorityKey string, timestampMS int64) storage.GeneratedAsset {
	t.Helper()
	ctx := context.Background()
	asset, job, _, err := fixture.database.RequestThumbnail(ctx, open.LibraryID, open.BlobID,
		"agent-cover-"+priorityKey, storage.ThumbnailParameters{Width: 1280, Height: 720,
			TimestampMS: timestampMS, RecipeVersion: "provider-scene-cover-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.ClaimJob(ctx, job.ID, "test-worker", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.CompleteGeneratedAsset(ctx, asset.ID, job.ID, asset.ID+".jpg",
		strings.Repeat("b", 64), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.FinishJob(ctx, job.ID, storage.FinishJobParams{WorkerID: "test-worker",
		Status: storage.JobSucceeded, Result: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindAutomaticArtwork(ctx, storage.ArtworkRecipe{LibraryID: open.LibraryID,
		TargetKind: storage.ArtworkTargetScene, TargetID: open.SceneID, Role: string(storage.ArtworkRoleCover),
		Version: "provider-scene-cover-v1", PriorityKey: priorityKey}, asset.ID, "system:metadata-provider"); err != nil {
		t.Fatal(err)
	}
	return asset
}

// A person who asks for the automatic frame cover on a scene whose
// cover a metadata agent supplied gets it. The request is the scene's frame
// recipe (scene-cover-v1) with the picker's candidates across the video,
// the cover Velvet would pick by itself, queued for the person,
// with the start skip applied to candidates and the fallback frame; the agent's ready cover stays
// until the frame is ready, then the frame replaces it as the person's choice,
// and a later agent cover does not take it back. Catches a pending request
// losing its promotion to the agent's ready candidate. About 0.3 s on the
// reference machine (PostgreSQL fixture, one run).
func TestAPersonsAutomaticFrameCoverReplacesAnAgentCover(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, false, false)
	scene := fixture.watched(t, "scene.mp4", 'e')
	agent := fixture.agentCover(t, scene, "stashdb/image-1", 1)
	read := func() storage.CatalogArtwork {
		t.Helper()
		artwork, err := fixture.database.GetArtwork(ctx, scene.LibraryID, storage.ArtworkTargetScene,
			scene.SceneID, string(storage.ArtworkRoleCover))
		if err != nil {
			t.Fatal(err)
		}
		return artwork
	}
	if cover := read(); cover.AssetID != agent.ID {
		t.Fatalf("fixture cover = %+v; want the agent's", cover)
	}

	policy := storage.ProcessingPolicy{Mode: "standard"}
	sampling := policy.PreviewWindow()
	sampling.Start = storage.PreviewSkip{Unit: storage.PreviewSkipPercent, Value: 35}
	policy.PreviewSampling = &sampling
	if err := fixture.database.SetProcessingPolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}

	artwork, asset, job, created, err := fixture.service.StartArtwork(ctx, scene.LibraryID, StartArtworkParams{
		TargetKind: storage.ArtworkTargetScene, TargetID: scene.SceneID, Role: string(storage.ArtworkRoleCover),
		IdempotencyKey: "person-automatic-frame", Actor: "person"})
	if err != nil || !created || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("automatic frame request = job %+v created=%t, %v", job, created, err)
	}
	var parameters struct {
		RecipeVersion  string  `json:"recipeVersion"`
		TimestampMS    int64   `json:"timestampMs"`
		PickFromMS     []int64 `json:"pickFromMs"`
		PickDurationMS int64   `json:"pickDurationMs"`
	}
	if err := json.Unmarshal(asset.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	if parameters.RecipeVersion != "scene-cover-v1" || parameters.TimestampMS != 21_000 ||
		parameters.PickDurationMS != 60_000 || len(parameters.PickFromMS) == 0 {
		t.Fatalf("automatic frame parameters = %s; want candidates and a fallback after the start skip", asset.Parameters)
	}
	for _, timestamp := range parameters.PickFromMS {
		if timestamp < 21_000 {
			t.Fatalf("automatic frame candidate %d is before the configured start", timestamp)
		}
	}

	if artwork.AssetID != agent.ID {
		t.Fatalf("pending request replaced the ready agent cover: %+v", artwork)
	}

	if ran := fixture.await(t, 1); ran[0] != asset.ID {
		t.Fatalf("ran %v; want the person's frame %s", ran, asset.ID)
	}
	cover := read()
	if cover.AssetID != asset.ID || cover.RecipeVersion != "scene-cover-v1" || cover.SelectedBy != "person" {
		t.Fatalf("ready frame cover = %+v; want the person's automatic frame %s", cover, asset.ID)
	}

	fixture.agentCover(t, scene, "stashdb/image-0", 2)
	if cover := read(); cover.AssetID != asset.ID {
		t.Fatalf("a later agent cover replaced the person's frame: %+v", cover)
	}
}

// The walk's picked frame cover that the gate held
// while an agent's cover could still come is left stale, and stays stale once
// the agent's cover arrives. A person's request for the automatic frame is the
// same asset, the cover Velvet picks by itself, so it is made again for them
// rather than answered as it is, and replaces the agent's cover once ready.
// Catches the request returning the stale frame with nothing queued. About
// 0.3 s on the reference machine (PostgreSQL fixture, one run; the gate is held
// through HoldAwaitedSceneCover, never by waiting).
func TestAPersonsAutomaticFrameCoverRemakesTheFrameTheGateHeld(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, false, false)
	scene := fixture.watched(t, "scene.mp4", 'f')
	fixture.coverProvider(t, true)
	recipe, err := fixture.database.ResolveArtworkRecipe(ctx, scene.LibraryID, storage.ArtworkTargetScene,
		scene.SceneID, string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	walked, walkJob, _, err := fixture.database.RequestThumbnail(ctx, scene.LibraryID, recipe.BlobID,
		"presentation-artwork-"+scene.SceneID, AutomaticSceneCoverParameters(recipe))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindArtwork(ctx, recipe, walked.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	if held, err := fixture.database.HoldAwaitedSceneCover(ctx, walkJob.ID); err != nil || !held {
		t.Fatalf("gate hold = %t, %v; want the walk's frame held", held, err)
	}
	if asset := fixture.asset(t, walked.ID); asset.Status != string(storage.GeneratedAssetStale) {
		t.Fatalf("held frame = %s; want it stale", asset.Status)
	}
	agent := fixture.agentCover(t, scene, "stashdb/image-1", 1)

	_, asset, job, created, err := fixture.service.StartArtwork(ctx, scene.LibraryID, StartArtworkParams{
		TargetKind: storage.ArtworkTargetScene, TargetID: scene.SceneID, Role: string(storage.ArtworkRoleCover),
		IdempotencyKey: "person-automatic-frame", Actor: "person"})
	if err != nil || !created || asset.ID != walked.ID || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("automatic frame request = asset %s job %+v created=%t, %v; want the walk's frame %s queued",
			asset.ID, job, created, err, walked.ID)
	}
	if ran := fixture.await(t, 1); ran[0] != walked.ID {
		t.Fatalf("ran %v; want the walk's frame %s", ran, walked.ID)
	}
	cover, err := fixture.database.GetArtwork(ctx, scene.LibraryID, storage.ArtworkTargetScene, scene.SceneID,
		string(storage.ArtworkRoleCover))
	if err != nil || cover.AssetID != walked.ID || cover.SelectedBy != "person" {
		t.Fatalf("cover = %+v, %v; want the person's automatic frame over the agent's %s", cover, err, agent.ID)
	}
}
