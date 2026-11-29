package jobs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// coverProvider adds a stash-box provider that can supply a scene cover to the
// fixture's library and, with searchExisting, starts its search of existing
// scenes, which holds every scene's frame-grab cover until it reaches it.
func (fixture sceneOpenAssetFixture) coverProvider(t *testing.T, searchExisting bool) storage.MetadataProvider {
	t.Helper()
	ctx := context.Background()
	created, err := fixture.database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: "stashdb", Name: "StashDB", Version: "stash-box-v1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://stashdb.example/graphql",
		HostApprovals: []string{"stashdb.example"}, ImageHosts: []string{"images.stashdb.example"},
		AllowedFields: []string{"external_alias", "scene_image_set"}, RequestBudget: 25})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := fixture.database.UpdateMetadataProviderPolicy(ctx, created.ID,
		storage.UpdateMetadataProviderPolicyParams{OutboundEnabled: true, AutoGalleryPull: true,
			SearchExisting: searchExisting, ContentProfile: storage.MetadataContentProfileAdult}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

// automaticFrameCover requests and binds the scene's automatic frame cover as
// the older presentation walk did, and returns its asset and job.
func (fixture sceneOpenAssetFixture) automaticFrameCover(t *testing.T,
	open SceneOpenAssetRequest) (storage.GeneratedAsset, storage.Job) {
	t.Helper()
	ctx := context.Background()
	recipe, err := fixture.database.ResolveArtworkRecipe(ctx, open.LibraryID, storage.ArtworkTargetScene,
		open.SceneID, string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	cover, job, _, err := fixture.database.RequestThumbnail(ctx, open.LibraryID, recipe.BlobID,
		"presentation-artwork-"+open.SceneID, storage.ThumbnailParameters{Width: recipe.Width,
			Height: recipe.Height, TimestampMS: recipe.TimestampMS, RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindArtwork(ctx, recipe, cover.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	return cover, job
}

// An automatic frame-cover job
// queued before the gate (or by any path outside it) is checked again at
// launch: while an agent cover may still come, it never runs; it is cancelled
// and its asset left stale, for the walk to ask again once the gate releases.
func TestAQueuedFrameCoverJobWaitsForTheGateAtLaunch(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, false, false)
	scene := fixture.watched(t, "scene.mp4", 'c')
	cover, job := fixture.automaticFrameCover(t, scene)
	fixture.coverProvider(t, true)
	fixture.service.launchInLane(job, workerLaneForAsset(job, cover))
	fixture.quiet(t, "an automatic frame cover ran while an agent cover may still come")
	if held, err := fixture.database.GetJob(ctx, scene.LibraryID, job.ID); err != nil || held.Status != storage.JobCancelled {
		t.Fatalf("held frame job = %+v, %v; want it cancelled", held, err)
	}
	if asset := fixture.asset(t, cover.ID); asset.Status != string(storage.GeneratedAssetStale) {
		t.Fatalf("held frame cover = %s; want it stale for the walk", asset.Status)
	}
}

// A person's explicit cover
// request (StartArtwork, choosing a frame) is never held, on a scene an agent
// cover may still come for: it is queued for the person and runs.
func TestStartArtworkIsNeverHeldByTheGate(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, false, false)
	scene := fixture.watched(t, "scene.mp4", 'd')
	fixture.coverProvider(t, true)
	timestamp := int64(12_000)
	_, asset, job, created, err := fixture.service.StartArtwork(ctx, scene.LibraryID, StartArtworkParams{
		TargetKind: storage.ArtworkTargetScene, TargetID: scene.SceneID, Role: string(storage.ArtworkRoleCover),
		IdempotencyKey: "person-frame", Actor: "person", RenditionID: scene.RenditionID, TimestampMS: &timestamp})
	if err != nil || !created || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("explicit cover = job %+v created=%t, %v", job, created, err)
	}
	if ran := fixture.await(t, 1); ran[0] != asset.ID {
		t.Fatalf("ran %v; want the person's frame %s", ran, asset.ID)
	}
}

// When a scene's discovery
// run ends, which may release its frame-cover gate, the presentation walk is
// woken for the scene's blobs rather than waiting for its next full pass.
func TestADiscoveryRunThatEndsWakesTheScenesBlobs(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'e')
	provider := fixture.coverProvider(t, false)
	fixture.service.metadataProvider = &pluginReadinessRunner{ready: map[string]bool{provider.ID: true}}
	request := `{"providerId":"` + provider.ID + `","entityId":"` + scene.SceneID +
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`
	queued, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "discovery-run", MaxAttempts: 3, ProgressTotal: 1,
		ProgressUnit: "entity", RequestJSON: []byte(request)})
	if err != nil {
		t.Fatal(err)
	}
	job, err := fixture.database.ClaimJob(ctx, queued.ID, fixture.service.workerID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fixture.service.runMetadataProvider(ctx, job)
	fixture.service.mutex.Lock()
	_, woken := fixture.service.wokenPresentations[scene.BlobID]
	fixture.service.mutex.Unlock()
	if !woken {
		t.Fatal("a scene's discovery run ended without waking the walk for its blob")
	}
}

// The gate is checked again in the
// claim itself, after every admission wait. A frame job that passed the early
// check waits behind the processing pause; meanwhile a provider starts
// searching the library. When the pause lifts, the claim holds the job: it
// never runs, and its asset is left stale for the walk.
func TestTheClaimChecksTheGateAfterAdmission(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'f')
	cover, job := fixture.automaticFrameCover(t, scene)
	fixture.service.launchInLane(job, workerLaneForAsset(job, cover))
	fixture.quiet(t, "a background frame cover ran while processing was paused")
	fixture.coverProvider(t, true)
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		held, err := fixture.database.GetJob(ctx, scene.LibraryID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if held.Status == storage.JobCancelled {
			break
		}
		if fixture.runner.ranAsset(cover.ID) || time.Now().After(deadline) {
			t.Fatalf("frame job after the pause = %s, ran=%t; want it held at its claim", held.Status,
				fixture.runner.ranAsset(cover.ID))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if asset := fixture.asset(t, cover.ID); asset.Status != string(storage.GeneratedAssetStale) {
		t.Fatalf("held frame cover = %s; want it stale for the walk", asset.Status)
	}
}

// An older server still running after
// the migration can queue a scene's discovery and clear its target without
// recording the run. Each presentation pass reconciles: the queued job gets
// its run, and the walk asks for no frame cover while it is queued.
func TestAWalkPassRecordsDiscoveryRunsAnOlderServerQueued(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'g')
	provider := fixture.coverProvider(t, false)
	request := `{"providerId":"` + provider.ID + `","entityId":"` + scene.SceneID +
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`
	if _, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "older-server-discovery", MaxAttempts: 3,
		ProgressTotal: 1, ProgressUnit: "entity", RequestJSON: []byte(request)}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.scheduleMissingPresentationAssets(ctx, false); err != nil {
		t.Fatal(err)
	}
	artwork, err := fixture.database.GetArtwork(ctx, scene.LibraryID, storage.ArtworkTargetScene, scene.SceneID,
		string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	if artwork.AssetID != "" {
		t.Fatalf("the walk asked for a frame cover %+v while an older server's discovery run is queued", artwork)
	}
}

// Cancelling a queued scene discovery
// job never reaches its runner, but may release the scene's frame-cover gate
// all the same: the cancellation wakes the walk for the scene's blobs.
func TestCancellingAQueuedDiscoveryJobWakesTheScenesBlobs(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'h')
	provider := fixture.coverProvider(t, false)
	request := `{"providerId":"` + provider.ID + `","entityId":"` + scene.SceneID +
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`
	job, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "cancelled-discovery", MaxAttempts: 3, ProgressTotal: 1,
		ProgressUnit: "entity", RequestJSON: []byte(request)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.Cancel(ctx, scene.LibraryID, job.ID); err != nil {
		t.Fatal(err)
	}
	fixture.service.mutex.Lock()
	_, woken := fixture.service.wokenPresentations[scene.BlobID]
	fixture.service.mutex.Unlock()
	if !woken {
		t.Fatal("cancelling a scene's discovery job did not wake the walk for its blob")
	}
}

// A discovery job that ends before its
// run (no metadata worker, or a skipped lookup) still wakes its scene.
func TestADiscoveryJobThatEndsEarlyWakesItsScene(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'i')
	provider := fixture.coverProvider(t, false)
	fixture.service.metadataProvider = nil
	request := `{"providerId":"` + provider.ID + `","entityId":"` + scene.SceneID +
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`
	queued, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "early-end", MaxAttempts: 3, ProgressTotal: 1,
		ProgressUnit: "entity", RequestJSON: []byte(request)})
	if err != nil {
		t.Fatal(err)
	}
	job, err := fixture.database.ClaimJob(ctx, queued.ID, fixture.service.workerID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fixture.service.runMetadataProvider(ctx, job)
	fixture.service.mutex.Lock()
	_, woken := fixture.service.wokenPresentations[scene.BlobID]
	fixture.service.mutex.Unlock()
	if !woken {
		t.Fatal("a discovery job that ended without a worker did not wake its scene")
	}
}

// deferringClaimRepository's claims report the frame-cover gate unreadable.
type deferringClaimRepository struct {
	*storage.Database
	claims atomic.Int64
}

func (repository *deferringClaimRepository) ClaimJob(context.Context, string, string, time.Duration) (storage.Job, error) {
	repository.claims.Add(1)
	return storage.Job{}, storage.ErrClaimDeferred
}

// A claim the frame-cover gate defers
// leaves the job queued, to be tried again; it never finishes it as a claim
// failure.
func TestADeferredClaimLeavesTheJobQueued(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, false, false)
	scene := fixture.watched(t, "scene.mp4", 'j')
	cover, job := fixture.automaticFrameCover(t, scene)
	repository := &deferringClaimRepository{Database: fixture.database}
	service, err := New(repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetGeneratedAssetRunner(fixture.runner)
	service.launchInLane(job, workerLaneForAsset(job, cover))
	deadline := time.Now().Add(5 * time.Second)
	for repository.claims.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if repository.claims.Load() == 0 {
		t.Fatal("the job was never claimed")
	}
	time.Sleep(200 * time.Millisecond)
	if queued, err := fixture.database.GetJob(ctx, scene.LibraryID, job.ID); err != nil || queued.Status != storage.JobQueued {
		t.Fatalf("job after a deferred claim = %s (%s), %v; want it still queued", queued.Status, queued.Error.Code, err)
	}
}
