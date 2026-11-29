package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

var errGateUnreadable = errors.New("frame-cover gate unreadable")

// claimAttempt is one deferred claim of a job: when it was asked for, and the
// earliest time its backoff lets it be asked for again.
type claimAttempt struct {
	at, retryAt time.Time
}

// claimAttempts records each deferred claim by job.
type claimAttempts struct {
	mutex sync.Mutex
	byJob map[string][]claimAttempt
}

func (attempts *claimAttempts) record(jobID string, attempt claimAttempt) {
	attempts.mutex.Lock()
	defer attempts.mutex.Unlock()
	if attempts.byJob == nil {
		attempts.byJob = map[string][]claimAttempt{}
	}
	attempts.byJob[jobID] = append(attempts.byJob[jobID], attempt)
}

// tried is how many of jobIDs were asked for at least once.
func (attempts *claimAttempts) tried(jobIDs []string) int {
	attempts.mutex.Lock()
	defer attempts.mutex.Unlock()
	count := 0
	for _, id := range jobIDs {
		if len(attempts.byJob[id]) > 0 {
			count++
		}
	}
	return count
}

// checkSpacing fails t for every claim asked for before the backoff its
// job's previous claim recorded had passed. It reads only the order of each
// job's own attempts, not how long the run took, so a slow runner cannot
// fail it: a claim after a backoff has passed is the scheduler working.
func (attempts *claimAttempts) checkSpacing(t *testing.T) {
	t.Helper()
	attempts.mutex.Lock()
	defer attempts.mutex.Unlock()
	claims, again, early := 0, 0, []string{}
	for id, list := range attempts.byJob {
		claims += len(list)
		for index := 1; index < len(list); index++ {
			again++
			if previous := list[index-1]; list[index].at.Before(previous.retryAt) {
				early = append(early, fmt.Sprintf("%s claim %d asked %v before its backoff passed", id, index+1,
					previous.retryAt.Sub(list[index].at).Round(time.Millisecond)))
			}
		}
	}
	t.Logf("%d deferred claims of %d jobs; %d asked again", claims, len(attempts.byJob), again)
	if len(early) > 0 {
		slices.Sort(early)
		shown := early[:min(len(early), 8)]
		t.Fatalf("%d claims asked before their job's backoff passed, among them:\n%s", len(early),
			strings.Join(shown, "\n"))
	}
}

// claimLiveness bounds how long a test waits for work that must eventually
// happen. It is a failure deadline, not the observation window: the
// assertions do not depend on it.
const claimLiveness = time.Minute

// gateErrorRepository is storage whose frame-cover gate cannot be read for
// frames: their claims are deferred as storage defers them, and recorded.
type gateErrorRepository struct {
	*storage.Database
	frames   map[string]bool
	attempts claimAttempts
}

func (repository *gateErrorRepository) ClaimJob(ctx context.Context, jobID, workerID string,
	lease time.Duration) (storage.Job, error) {
	if !repository.frames[jobID] {
		return repository.Database.ClaimJob(ctx, jobID, workerID, lease)
	}
	attempt := claimAttempt{at: time.Now()}
	err := repository.Database.DeferJobClaim(ctx, jobID, errGateUnreadable)
	var deferred *storage.ClaimDeferredError
	if errors.As(err, &deferred) {
		attempt.retryAt = deferred.RetryAt
	}
	repository.attempts.record(jobID, attempt)
	return storage.Job{}, err
}

// While the gate cannot be
// read, each frame is tried and then waits out the backoff its deferral
// recorded: the lane does not spin on the oldest frames, and newer
// thumbnails behind them run.
func TestAPersistentGateErrorBacksOffAndLetsOtherThumbnailsRun(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	repository := &gateErrorRepository{Database: fixture.database, frames: map[string]bool{}}
	frames := []string{}
	for index := 0; index < 32; index++ {
		blob, _ := fixture.addNamedVideo(t, "frame-"+strconv.Itoa(index)+".mp4")
		_, job, _, err := fixture.database.RequestThumbnail(ctx, fixture.library.ID, blob, "frame-"+strconv.Itoa(index),
			storage.ThumbnailParameters{Width: 1280, Height: 720, TimestampMS: 12_000, RecipeVersion: "scene-cover-v1"})
		if err != nil {
			t.Fatal(err)
		}
		repository.frames[job.ID] = true
		frames = append(frames, job.ID)
	}
	others := []string{}
	for index := 0; index < 4; index++ {
		blob, _ := fixture.addNamedVideo(t, "other-"+strconv.Itoa(index)+".mp4")
		_, job, _, err := fixture.database.RequestThumbnail(ctx, fixture.library.ID, blob, "other-"+strconv.Itoa(index),
			storage.ThumbnailParameters{Width: 640, Height: 360, TimestampMS: 1_000, RecipeVersion: "marker-frame-v2"})
		if err != nil {
			t.Fatal(err)
		}
		others = append(others, job.ID)
	}
	service := newPipelineService(t, repository, completingAssetRunner{database: fixture.database})
	service.processingControl = nil
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	ran := func() int {
		count := 0
		for _, id := range others {
			if job, err := fixture.database.GetJob(ctx, fixture.library.ID, id); err == nil &&
				job.Status == storage.JobSucceeded {
				count++
			}
		}
		return count
	}
	deadline := time.Now().Add(claimLiveness)
	for time.Now().Before(deadline) && (ran() < len(others) || repository.attempts.tried(frames) < len(frames)) {
		time.Sleep(20 * time.Millisecond)
	}
	// A spinning lane asks again at once; give it a moment to show itself.
	time.Sleep(500 * time.Millisecond)
	repository.attempts.checkSpacing(t)
	if count := ran(); count != len(others) {
		t.Fatalf("%d of %d newer thumbnails ran while the frames' gate was unreadable", count, len(others))
	}
	if count := repository.attempts.tried(frames); count != len(frames) {
		t.Fatalf("%d of %d frames were tried", count, len(frames))
	}
}

// unrecordedDeferralRepository defers every frame claim without recording a
// backoff, as storage does when the database itself is what failed, and lists
// the same frames on every pass.
type unrecordedDeferralRepository struct {
	*storage.Database
	jobs     []storage.Job
	attempts claimAttempts
}

func (repository *unrecordedDeferralRepository) ListRunnableJobs(context.Context, storage.JobType,
	int) ([]storage.Job, error) {
	return nil, nil
}

func (repository *unrecordedDeferralRepository) ListRunnableGeneratedAssetJobs(_ context.Context,
	lane storage.GeneratedAssetJobLane, _ int) ([]storage.Job, error) {
	if lane == storage.GeneratedAssetJobLaneBackground {
		return repository.jobs, nil
	}
	return nil, nil
}

// ListViewPriorityGeneratedAssetJobs lists no scrubber priority marks:
// every frame is backlog.
func (repository *unrecordedDeferralRepository) ListViewPriorityGeneratedAssetJobs(context.Context,
	storage.GeneratedAssetJobLane, int, bool) ([]storage.Job, error) {
	return nil, nil
}

// GetProcessingPolicy runs the whole backlog: the frames are
// covers, which the preview generation policy never holds.
func (repository *unrecordedDeferralRepository) GetProcessingPolicy(context.Context) (storage.ProcessingPolicy, error) {
	return storage.ProcessingPolicy{Mode: "standard",
		PreviewGeneration: &storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground}}, nil
}

// ClaimJob defers without a RetryAt, so the scheduler's own backoff, which
// starts once the claim returns, is the only one: the next claim may come
// no sooner than deferredClaimBackoff after this one returned.
func (repository *unrecordedDeferralRepository) ClaimJob(_ context.Context, jobID string, _ string,
	_ time.Duration) (storage.Job, error) {
	at := time.Now()
	repository.attempts.record(jobID, claimAttempt{at: at, retryAt: at.Add(deferredClaimBackoff)})
	return storage.Job{}, storage.ErrClaimDeferred
}

// The scheduler holds the
// backoff itself, so even a deferral storage could not record is not claimed
// back in a loop.
func TestABackoffHoldsWhenStorageCannotRecordIt(t *testing.T) {
	repository := &unrecordedDeferralRepository{}
	service, err := New(repository)
	if err != nil {
		t.Fatal(err)
	}
	service.processingControl = nil
	service.safetyNetInterval = time.Hour
	t.Cleanup(func() { _ = service.Close() })
	frames := []string{}
	for index := 0; index < 32; index++ {
		repository.jobs = append(repository.jobs, storage.Job{ID: "frame-" + strconv.Itoa(index), LibraryID: "library",
			Type: storage.JobTypeGeneratedAsset, Status: storage.JobQueued})
		frames = append(frames, "frame-"+strconv.Itoa(index))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.waiters.Add(1)
	go service.recoveryLoop(ctx)
	if err := service.launchRunnable(ctx, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(claimLiveness)
	for time.Now().Before(deadline) && repository.attempts.tried(frames) < len(frames) {
		time.Sleep(20 * time.Millisecond)
	}
	// A spinning lane asks again at once; give it a moment to show itself.
	time.Sleep(500 * time.Millisecond)
	repository.attempts.checkSpacing(t)
	if count := repository.attempts.tried(frames); count != len(frames) {
		t.Fatalf("%d of %d frames were tried", count, len(frames))
	}
}

// A worker whose claim write is
// held up past the gate's bound, by a writer holding the job's row for 6 s,
// runs the frame once the row is free; the job never fails as claim_failed.
func TestAWorkerSurvivesAClaimHeldUpPastTheGatesBound(t *testing.T) {
	ctx := context.Background()
	database, dsn := storagetest.OpenDSN(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "claim contention"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	runner := &sceneOpenAssetRunner{database: database, runs: make(chan string, 64)}
	service.SetGeneratedAssetRunner(runner)
	fixture := sceneOpenAssetFixture{backfillFixture: backfillFixture{database: database, library: library,
		source: source}, service: service, runner: runner}
	scene := fixture.watched(t, "scene.mp4", 'b')
	cover, job := fixture.automaticFrameCover(t, scene)
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	tx, err := raw.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT id FROM operational_jobs WHERE id=$1 FOR UPDATE`, job.ID); err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(6 * time.Second)
		_ = tx.Rollback()
		close(released)
	}()
	service.launchInLane(job, workerLaneForAsset(job, cover))
	<-released
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := database.GetJob(ctx, scene.LibraryID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == storage.JobFailed {
			t.Fatalf("a claim held up 6 s ended the job as %s/%s", current.Status, current.Error.Code)
		}
		if runner.ranAsset(cover.ID) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the frame did not run once the row was free")
}

// dispatchLostCoverRepull loses scene's agent cover on a recurring target of
// provider and has the scheduler dispatch its re-pull (the intent cleared,
// the target due again only after the refresh interval).
func (fixture sceneOpenAssetFixture) dispatchLostCoverRepull(t *testing.T, scene SceneOpenAssetRequest,
	provider storage.MetadataProvider) {
	t.Helper()
	ctx := context.Background()
	if err := fixture.database.DeferMetadataProviderRefresh(ctx, storage.MetadataProviderRefreshTarget{
		ProviderID: provider.ID, LibraryID: scene.LibraryID, EntityID: scene.SceneID, Purpose: "recurring",
		DueAt: time.Now().UTC().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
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
	due, err := fixture.database.ListDueMetadataProviderRefreshTargetsFor(ctx, time.Now().UTC().Add(time.Second), 10, false)
	if err != nil || len(due) != 1 || !due[0].CoverRepull {
		t.Fatalf("due = %+v, %v; want the re-pull", due, err)
	}
	if err := fixture.database.MarkMetadataProviderRefreshScheduled(ctx, due[0], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

// A re-pull job whose request
// has no coverRepull field (one written before the field existed) is still a
// re-pull: its recorded run says so. Rate-limited, it keeps its hold, and
// the target keeps its re-pull intent for the retry.
func TestARepullWithoutTheRequestFlagKeepsItsHoldAcrossA429(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'l')
	provider := fixture.coverProvider(t, false)
	fixture.dispatchLostCoverRepull(t, scene, provider)
	fixture.service.metadataProvider = &failingMetadataRunner{err: &metadataservice.RunFailure{Code: "rate_limited",
		Cause: errors.New("429"), RetryAt: time.Now().UTC().Add(time.Hour)}}
	fixture.runClaimed(t, scene, "older-repull", `{"providerId":"`+provider.ID+`","entityId":"`+scene.SceneID+
		`","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene"}`, provider.ID)
	if !fixture.heldScene(t, scene) {
		t.Fatal("a scene got a frame cover while its re-pull, written without the request flag, waits for its retry")
	}
	later, err := fixture.database.ListDueMetadataProviderRefreshTargetsFor(ctx, time.Now().UTC().Add(2*time.Hour), 10, false)
	if err != nil || len(later) != 1 || !later[0].CoverRepull || later[0].Purpose != "recurring" {
		t.Fatalf("target after the 429 = %+v, %v; want the recurring target with its re-pull intent", later, err)
	}
}

// A re-pull on an existing
// recurring target whose plugin is unavailable is retried after the plugin
// retry, not after the refresh interval the dispatch had already pushed the
// target out by.
func TestAnUnavailablePluginRetriesARecurringTargetsRepullSoon(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	scene := fixture.watched(t, "scene.mp4", 'p')
	provider := fixture.coverProvider(t, false)
	fixture.dispatchLostCoverRepull(t, scene, provider)
	fixture.service.metadataProvider = &failingMetadataRunner{err: metadataservice.ErrPluginUnavailable}
	fixture.runClaimed(t, scene, "unready-repull", `{"providerId":"`+provider.ID+`","entityId":"`+scene.SceneID+
		`","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene","coverRepull":true}`, provider.ID)
	if !fixture.heldScene(t, scene) {
		t.Fatal("a scene got a frame cover while its re-pull waits for the plugin")
	}
	soon, err := fixture.database.ListDueMetadataProviderRefreshTargetsFor(ctx,
		time.Now().UTC().Add(discoveryPluginRetry+time.Minute), 10, false)
	if err != nil || len(soon) != 1 || !soon[0].CoverRepull || soon[0].Purpose != "recurring" {
		t.Fatalf("targets due within the plugin retry = %+v, %v; want the recurring target's re-pull", soon, err)
	}
}

// A run that ends without
// trying its scene keeps the hold only if its intent is written; a write that
// fails must not end the job, or the run stops holding while the agent still
// owes the scene a cover. Here every write of a refresh target fails.
func TestAHoldThatCannotBeRestoredDoesNotEndTheJob(t *testing.T) {
	ctx := context.Background()
	database, dsn := storagetest.OpenDSN(t)
	fixture := sceneOpenAssetFixture{backfillFixture: newBackfillFixtureOn(t, database)}
	if err := database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard", Paused: true}); err != nil {
		t.Fatal(err)
	}
	service, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	fixture.service = service
	scene := fixture.watched(t, "scene.mp4", 'k')
	provider := fixture.coverProvider(t, false)
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(ctx, `CREATE FUNCTION refuse_refresh_target() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'refresh target writes refused'; END $$;
		CREATE TRIGGER refuse_refresh_target BEFORE INSERT OR UPDATE ON metadata_provider_refresh_targets
		FOR EACH ROW EXECUTE FUNCTION refuse_refresh_target()`); err != nil {
		t.Fatal(err)
	}
	fixture.service.metadataProvider = &failingMetadataRunner{err: metadataservice.ErrPluginUnavailable}
	fixture.runClaimed(t, scene, "unready-discovery", `{"providerId":"`+provider.ID+`","entityId":"`+scene.SceneID+
		`","actor":"system:stash-migration-discovery","purpose":"discovery","kind":"scene"}`, provider.ID)
	jobs, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: scene.LibraryID,
		Type: storage.JobTypeMetadataProvider, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.IdempotencyKey == "unready-discovery" && job.Status == storage.JobFailed {
			t.Fatalf("the run was failed though its hold could not be restored: %s", job.Error.Code)
		}
	}
	if !fixture.heldScene(t, scene) {
		t.Fatal("a scene got a frame cover while its run's hold could not be restored")
	}
}

// newBackfillFixtureOn is newBackfillFixture over database.
func newBackfillFixtureOn(t *testing.T, database *storage.Database) backfillFixture {
	t.Helper()
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Cover hold"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return backfillFixture{database: database, library: library, source: source}
}
