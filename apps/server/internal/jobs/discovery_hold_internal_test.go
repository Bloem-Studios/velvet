package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// failingMetadataRunner reports its plugin ready but fails every run with err.
type failingMetadataRunner struct {
	pluginReadinessRunner
	err error
}

func (runner *failingMetadataRunner) RunWithIDOptions(context.Context, string, string, string, string,
	metadataservice.RunOptions) (metadataservice.RunResult, error) {
	return metadataservice.RunResult{}, runner.err
}

// heldScene reports whether the walk holds the scene's frame cover.
func (fixture sceneOpenAssetFixture) heldScene(t *testing.T, open SceneOpenAssetRequest) bool {
	t.Helper()
	targets, _, err := fixture.database.ListPresentationAssetTargetPage(context.Background(),
		storage.PresentationAssetTargetPage{BlobIDs: []string{open.BlobID}, Limit: 10, MaxTargets: 10, IncludeCovered: true})
	if err != nil || len(targets) != 1 {
		t.Fatalf("targets = %+v, %v", targets, err)
	}
	return !targets[0].NeedsArtwork
}

// runClaimed creates request as a metadata job of open's library, claims it
// and runs it with fixture's service.
func (fixture sceneOpenAssetFixture) runClaimed(t *testing.T, open SceneOpenAssetRequest, key, request string,
	record string) {
	t.Helper()
	ctx := context.Background()
	queued, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: open.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: key, MaxAttempts: 1, ProgressTotal: 1,
		ProgressUnit: "entity", RequestJSON: []byte(request)})
	if err != nil {
		t.Fatal(err)
	}
	if record != "" {
		if err := fixture.database.RecordSceneMetadataDiscoveryRun(ctx, record, open.SceneID, queued.ID); err != nil {
			t.Fatal(err)
		}
	}
	job, err := fixture.database.ClaimJob(ctx, queued.ID, fixture.service.workerID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fixture.service.runMetadataProvider(ctx, job)
}

// A dispatched discovery whose plugin
// stops being ready before it runs keeps its hold: the run ends on the
// plugin, and its durable discovery is restored, so the scene still waits
// and is counted as held, until the plugin is back or the provider is off.
func TestADiscoveryWhosePluginIsUnavailableKeepsItsHold(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'k')
	provider := fixture.coverProvider(t, false)
	fixture.service.metadataProvider = &failingMetadataRunner{err: metadataservice.ErrPluginUnavailable}
	fixture.runClaimed(t, scene, "unready-discovery", `{"providerId":"`+provider.ID+`","entityId":"`+scene.SceneID+
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`, provider.ID)
	if !fixture.heldScene(t, scene) {
		t.Fatal("a scene got a frame cover once its discovery's plugin was unavailable")
	}
	if held, err := fixture.database.CountSceneCoversHeldByProvider(ctx, provider.ID); err != nil || held != 1 {
		t.Fatalf("held scenes = %d, %v; want the scene counted while the plugin is not ready", held, err)
	}
}

// A lost agent cover's re-pull on
// a recurring target, dispatched (its intent cleared) and then rate-limited
// (429), keeps its hold: the deferral writes the target back with its
// re-pull intent, so the scene waits and the retry is a re-pull again.
func TestARateLimitedRepullKeepsItsHold(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'l')
	provider := fixture.coverProvider(t, false)
	past := time.Now().UTC().Add(-time.Minute)
	if err := fixture.database.DeferMetadataProviderRefresh(ctx, storage.MetadataProviderRefreshTarget{
		ProviderID: provider.ID, LibraryID: scene.LibraryID, EntityID: scene.SceneID, Purpose: "recurring",
		DueAt: past}); err != nil {
		t.Fatal(err)
	}
	// The scene's agent cover is lost: its re-pull is an intent on the
	// recurring target.
	cover, job, _, err := fixture.database.RequestThumbnail(ctx, scene.LibraryID, scene.BlobID, "provider-cover",
		storage.ThumbnailParameters{Width: 1280, Height: 720, RecipeVersion: "provider-scene-cover-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.ClaimGeneratedAsset(ctx, cover.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.CompleteGeneratedAsset(ctx, cover.ID, job.ID, cover.ID+".jpg", strings.Repeat("a", 64), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindAutomaticArtwork(ctx, storage.ArtworkRecipe{LibraryID: scene.LibraryID,
		TargetKind: storage.ArtworkTargetScene, TargetID: scene.SceneID, Role: string(storage.ArtworkRoleCover),
		Version: "provider-scene-cover-v1", PriorityKey: "stashdb/image-1"}, cover.ID, "system:metadata-provider"); err != nil {
		t.Fatal(err)
	}
	if lost, err := fixture.database.RecoverLostSceneCover(ctx, scene.LibraryID, cover.ID); err != nil || lost.Kind != "agent" {
		t.Fatalf("lost agent cover = %+v, %v", lost, err)
	}
	// Dispatch: the scheduler records the run and clears the intent.
	due, err := fixture.database.ListDueMetadataProviderRefreshTargetsFor(ctx, time.Now().UTC().Add(time.Second), 10, false)
	if err != nil || len(due) != 1 || !due[0].CoverRepull {
		t.Fatalf("due = %+v, %v; want the re-pull", due, err)
	}
	if err := fixture.database.MarkMetadataProviderRefreshScheduled(ctx, due[0], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	fixture.service.metadataProvider = &failingMetadataRunner{err: &metadataservice.RunFailure{Code: "rate_limited",
		Cause: errors.New("429"), RetryAt: time.Now().UTC().Add(time.Hour)}}
	fixture.runClaimed(t, scene, "rate-limited-repull", `{"providerId":"`+provider.ID+`","entityId":"`+scene.SceneID+
		`","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene","coverRepull":true}`, provider.ID)
	if !fixture.heldScene(t, scene) {
		t.Fatal("a scene got a frame cover while its rate-limited re-pull waits for its retry")
	}
	later, err := fixture.database.ListDueMetadataProviderRefreshTargetsFor(ctx, time.Now().UTC().Add(2*time.Hour), 10, false)
	if err != nil || len(later) != 1 || !later[0].CoverRepull || later[0].Purpose != "recurring" {
		t.Fatalf("target after the 429 = %+v, %v; want the recurring target with its re-pull intent", later, err)
	}
}

// A re-pull on a recurring target
// that ends, here cancelled before it started, wakes its scene like a
// discovery does: the wake follows the recorded cover-holding run, not the
// purpose.
func TestAnEndedRecurringRepullWakesItsScene(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'm')
	provider := fixture.coverProvider(t, false)
	request := `{"providerId":"` + provider.ID + `","entityId":"` + scene.SceneID +
		`","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene","coverRepull":true}`
	job, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "recurring-repull", MaxAttempts: 3, ProgressTotal: 1,
		ProgressUnit: "entity", RequestJSON: []byte(request)})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.database.RecordSceneMetadataDiscoveryRun(ctx, provider.ID, scene.SceneID, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.Cancel(ctx, scene.LibraryID, job.ID); err != nil {
		t.Fatal(err)
	}
	fixture.service.mutex.Lock()
	_, woken := fixture.service.wokenPresentations[scene.BlobID]
	fixture.service.mutex.Unlock()
	if !woken {
		t.Fatal("an ended recurring re-pull did not wake its scene")
	}
}
