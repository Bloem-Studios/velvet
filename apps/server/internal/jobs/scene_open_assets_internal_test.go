package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// sceneOpenAssetRunner completes the generated assets it is given (or parks
// them, with park) and reports each asset on runs: a completed one once its
// completion is written, so a test that has seen it can read it as ready, and
// a parked one as it parks.
type sceneOpenAssetRunner struct {
	parkedAssetRunner
	database *storage.Database
	park     bool
	mutex    sync.Mutex
	ran      []string
	runs     chan string
}

func (runner *sceneOpenAssetRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	runner.mutex.Lock()
	runner.ran = append(runner.ran, assetID)
	runner.mutex.Unlock()
	if runner.park {
		runner.runs <- assetID
		<-ctx.Done()
		return storage.GeneratedAsset{}, ctx.Err()
	}
	// Reported after the completion is written, failed or not: a test that saw the
	// run start and then read the asset raced the write on a loaded runner.
	defer func() { runner.runs <- assetID }()
	if _, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
		return storage.GeneratedAsset{}, err
	}
	return runner.database.CompleteGeneratedAsset(ctx, assetID, jobID, assetID+".bin", strings.Repeat("a", 64), 10)
}

func (runner *sceneOpenAssetRunner) ranAsset(assetID string) bool {
	runner.mutex.Lock()
	defer runner.mutex.Unlock()
	return slices.Contains(runner.ran, assetID)
}

type sceneOpenAssetFixture struct {
	backfillFixture
	service *Service
	runner  *sceneOpenAssetRunner
}

// newSceneOpenAssetFixture is a service over a PostgreSQL library of the
// test's own (storagetest), never the shared QA database, with background
// work paused when paused.
func newSceneOpenAssetFixture(t *testing.T, paused, park bool) sceneOpenAssetFixture {
	t.Helper()
	fixture := sceneOpenAssetFixture{backfillFixture: newBackfillFixture(t)}
	if err := fixture.database.SetProcessingPolicy(context.Background(),
		storage.ProcessingPolicy{Mode: "standard", Paused: paused}); err != nil {
		t.Fatal(err)
	}
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	fixture.runner = &sceneOpenAssetRunner{database: fixture.database, park: park, runs: make(chan string, 64)}
	service.SetGeneratedAssetRunner(fixture.runner)
	fixture.service = service
	return fixture
}

// watched adds a video and returns the open of its rendition.
func (fixture sceneOpenAssetFixture) watched(t *testing.T, name string, digit byte) SceneOpenAssetRequest {
	t.Helper()
	blobID, renditionID := fixture.addVideo(t, name, digit, 60_000)
	targets, _, err := fixture.database.ListPresentationAssetTargetPage(context.Background(),
		storage.PresentationAssetTargetPage{BlobIDs: []string{blobID}, Limit: 10, MaxTargets: 10, IncludeCovered: true})
	if err != nil || len(targets) != 1 {
		t.Fatalf("watched rendition targets = %+v, %v", targets, err)
	}
	return SceneOpenAssetRequest{LibraryID: fixture.library.ID, SceneID: targets[0].SceneID, RenditionID: renditionID,
		BlobID: blobID}
}

// backlog queues the walk's preview and sprite of request in the
// background and launches their jobs, as recovery would.
func (fixture sceneOpenAssetFixture) backlog(t *testing.T, request SceneOpenAssetRequest) map[string]storage.GeneratedAsset {
	t.Helper()
	target := storage.PresentationAssetRepairTarget{LibraryID: request.LibraryID, RenditionID: request.RenditionID,
		BlobID: request.BlobID, DurationMS: 60_000}
	assets := map[string]storage.GeneratedAsset{}
	for _, seek := range sceneOpenSeekRequests(target) {
		seek.parameters.SceneOpen = false
		asset, job, created, err := fixture.database.RequestSeekAsset(context.Background(), request.LibraryID,
			request.BlobID, seek.key, seek.parameters)
		if err != nil || !created || storage.JobRequestInteractive(string(job.RequestJSON)) {
			t.Fatalf("background %s = %+v %t %v", seek.parameters.Kind, job, created, err)
		}
		fixture.service.launchInLane(job, workerLaneForAsset(job, asset))
		assets[string(seek.parameters.Kind)] = asset
	}
	return assets
}

// await waits for count runs and returns their assets. It waits until shortly
// before the test binary's deadline, not a fixed few seconds, so a loaded
// runner slows it instead of failing it.
func (fixture sceneOpenAssetFixture) await(t *testing.T, count int) []string {
	t.Helper()
	var assets []string
	wait := 24 * time.Hour
	if end, ok := t.Deadline(); ok {
		remaining := time.Until(end)
		wait = max(remaining-30*time.Second, remaining/2)
	}
	deadline := time.After(wait)
	for len(assets) < count {
		select {
		case asset := <-fixture.runner.runs:
			assets = append(assets, asset)
		case <-deadline:
			t.Fatalf("ran %v; want %d runs", assets, count)
		}
	}
	return assets
}

// quiet fails if anything runs within a short wait.
func (fixture sceneOpenAssetFixture) quiet(t *testing.T, why string) {
	t.Helper()
	select {
	case asset := <-fixture.runner.runs:
		t.Fatalf("%s: asset %s ran", why, asset)
	case <-time.After(300 * time.Millisecond):
	}
}

func (fixture sceneOpenAssetFixture) asset(t *testing.T, id string) storage.GeneratedAsset {
	t.Helper()
	asset, err := fixture.database.GetGeneratedAsset(context.Background(), fixture.library.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return asset
}

// A scene a person plays runs ahead of the backlog. Its preview
// and sprite were queued behind an older backlog and background work is
// paused: the open promotes them, they run at once while the older backlog
// stays paused, and the sprite's timing (seek manifest) follows at the same
// priority. Nothing runs for a cover, a fingerprint,
// a seek video or a heatmap.
func TestSceneOpenRunsThePlayedRenditionAheadOfAPausedBacklog(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, false)
	older := fixture.watched(t, "older.mp4", 'a')
	played := fixture.watched(t, "played.mp4", 'b')
	olderAssets := fixture.backlog(t, older)
	playedAssets := fixture.backlog(t, played)
	fixture.quiet(t, "background work ran while paused")

	result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played)
	if err != nil || result.Queued != 2 || result.Skipped != "" {
		t.Fatalf("open = %+v, %v; want the preview and sprite promoted", result, err)
	}
	ran := fixture.await(t, 3) // preview, sprite, then the sprite's manifest
	for _, kind := range []string{"preview", "sprite"} {
		if !slices.Contains(ran, playedAssets[kind].ID) {
			t.Fatalf("the played %s did not run: %v", kind, ran)
		}
		if fixture.asset(t, playedAssets[kind].ID).Status != string(storage.GeneratedAssetReady) {
			t.Fatalf("the played %s is not ready", kind)
		}
	}
	kinds := map[string]bool{}
	for _, id := range ran {
		kinds[fixture.asset(t, id).Type] = true
	}
	if kinds["thumbnail"] || !kinds[string(storage.SeekAssetVTT)] || len(kinds) != 3 {
		t.Fatalf("ran asset types %v; want the preview, sprite and manifest only", kinds)
	}
	fixture.quiet(t, "the paused backlog ran after the open")
	for kind, asset := range olderAssets {
		if fixture.runner.ranAsset(asset.ID) || fixture.asset(t, asset.ID).Status != string(storage.GeneratedAssetPending) {
			t.Fatalf("the older backlog's %s left the paused queue", kind)
		}
	}
}

// Repeated opens never stack jobs. A second open inside the
// recheck window reads nothing; one after it finds every job already at
// scene-open priority and changes nothing.
func TestSceneOpenIsIdempotent(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, true)
	played := fixture.watched(t, "played.mp4", 'b')
	assets := fixture.backlog(t, played)
	if result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played); err != nil ||
		result.Queued != 2 {
		t.Fatalf("first open = %+v, %v", result, err)
	}
	jobs := map[string]string{}
	for kind, asset := range assets {
		jobs[kind] = fixture.asset(t, asset.ID).JobID
	}
	if result, _ := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played); result.Skipped != "recent" ||
		result.Queued != 0 {
		t.Fatalf("second open = %+v; want recent", result)
	}
	fixture.service.sceneOpenAssets.forgetRendition(played.RenditionID)
	if result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "another viewer", played); err != nil ||
		result.Queued != 0 || result.Skipped != "" {
		t.Fatalf("open after the recheck = %+v, %v; want nothing new", result, err)
	}
	for kind, asset := range assets {
		if job := fixture.asset(t, asset.ID).JobID; job != jobs[kind] {
			t.Fatalf("%s job changed %s -> %s on a repeated open", kind, jobs[kind], job)
		}
	}
	if active, err := fixture.database.CountActiveSceneOpenAssetJobs(context.Background(), 100); err != nil || active != 2 {
		t.Fatalf("active scene-open jobs = %d, %v; want 2", active, err)
	}
}

// The open's jobs pass the background pause but wait for
// resource admission, and shutdown stops them (they stay queued, durable).
// A source that is offline queues nothing, and a source hold is never
// retried. (Per-device breakers apply below the lane: generated assets plan
// hardware the same for every request, see generatedassets/devices.go.)
func TestSceneOpenHonoursResourcesShutdownAndSourceHolds(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, false)
	pressure := make(chan string, 1)
	pressure <- "Background work deferred: memory stall time 40.0% (limit 20.0%)."
	var reason string
	var mutex sync.Mutex
	fixture.service.SetBackgroundAdmission(func(context.Context) string {
		mutex.Lock()
		defer mutex.Unlock()
		select {
		case reason = <-pressure:
		default:
		}
		return reason
	}, 20*time.Millisecond)
	played := fixture.watched(t, "played.mp4", 'b')
	if result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played); err != nil ||
		result.Queued != 2 {
		t.Fatalf("open = %+v, %v", result, err)
	}
	fixture.quiet(t, "a scene-open job ran under memory pressure")
	mutex.Lock()
	reason = ""
	mutex.Unlock()
	fixture.await(t, 3) // preview, sprite, then the sprite's manifest

	// Shutdown: under pressure again, a new open's job never runs.
	stopped := fixture.watched(t, "stopped.mp4", 'c')
	mutex.Lock()
	reason = "Background work deferred: io stall time 40.0% (limit 20.0%)."
	mutex.Unlock()
	if result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", stopped); err != nil ||
		result.Queued != 2 {
		t.Fatalf("open before shutdown = %+v, %v", result, err)
	}
	if err := fixture.service.Close(); err != nil {
		t.Fatal(err)
	}
	fixture.quiet(t, "a scene-open job ran after shutdown")
	if active, err := fixture.database.CountActiveSceneOpenAssetJobs(context.Background(), 100); err != nil || active != 2 {
		t.Fatalf("queued scene-open jobs after shutdown = %d, %v; want 2 kept", active, err)
	}

	// Source holds and offline sources, on a fresh service.
	held := newSceneOpenAssetFixture(t, true, true)
	request := held.watched(t, "held.mp4", 'd')
	asset, job, _, err := held.database.RequestSeekAsset(context.Background(), request.LibraryID, request.BlobID,
		"presentation-preview-"+request.RenditionID, sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{
			RenditionID: request.RenditionID, DurationMS: 60_000})[0].parameters)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.database.ClaimGeneratedAsset(context.Background(), asset.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := held.database.FailGeneratedAsset(context.Background(), asset.ID, job.ID, "no_readable_copy",
		"No readable copy."); err != nil {
		t.Fatal(err)
	}
	if result, err := held.service.QueueSceneOpenAssets(context.Background(), "viewer", request); err != nil ||
		result.Retried != 0 {
		t.Fatalf("open of a held preview = %+v, %v; want no retry", result, err)
	}
	if status := held.asset(t, asset.ID).Status; status != string(storage.GeneratedAssetFailed) {
		t.Fatalf("held preview = %s; want it left to the source wait sweep", status)
	}
	offline := held.watched(t, "offline.mp4", 'e')
	if _, err := held.database.UpdateLibrarySource(context.Background(), held.source.ID, storage.CreateLibrarySourceParams{
		LibraryID: held.library.ID, Name: held.source.Name, Kind: held.source.Kind, Locator: held.source.Locator,
		Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if result, err := held.service.QueueSceneOpenAssets(context.Background(), "viewer", offline); err != nil ||
		result.Queued != 0 || result.Skipped != "unavailable" {
		t.Fatalf("open with the source offline = %+v, %v; want unavailable", result, err)
	}
}

// A failed asset is retried at most once per sceneOpenAssetRetry,
// never when the file is broken, and never past the walk's attempt limit.
func TestSceneOpenRetriesAFailureOncePerWindow(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, true)
	now := time.Now()
	fixture.service.sceneOpenAssets.now = func() time.Time { return now }
	played := fixture.watched(t, "played.mp4", 'b')
	preview := sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{RenditionID: played.RenditionID,
		DurationMS: 60_000})[0]
	asset, job, _, err := fixture.database.RequestSeekAsset(context.Background(), played.LibraryID, played.BlobID,
		preview.key, preview.parameters)
	if err != nil {
		t.Fatal(err)
	}
	fail := func(jobID, code string) {
		t.Helper()
		if _, err := fixture.database.ClaimGeneratedAsset(context.Background(), asset.ID, jobID); err != nil {
			t.Fatal(err)
		}
		if err := fixture.database.FailGeneratedAsset(context.Background(), asset.ID, jobID, code, "failed"); err != nil {
			t.Fatal(err)
		}
	}
	open := func() SceneOpenAssetResult {
		t.Helper()
		fixture.service.sceneOpenAssets.forgetRendition(played.RenditionID) // every open re-reads
		result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	fail(job.ID, "media_decode_failed")
	if result := open(); result.Retried != 1 {
		t.Fatalf("first open after a failure = %+v; want one retry", result)
	}
	fail(fixture.asset(t, asset.ID).JobID, "media_decode_failed")
	for range 3 {
		if result := open(); result.Retried != 0 {
			t.Fatalf("open inside the retry window = %+v; want no retry", result)
		}
	}
	now = now.Add(sceneOpenAssetRetry + time.Minute)
	if result := open(); result.Retried != 1 {
		t.Fatalf("open after the retry window = %+v; want one retry", result)
	}
	fail(fixture.asset(t, asset.ID).JobID, "media_damaged")
	now = now.Add(sceneOpenAssetRetry + time.Minute)
	if result := open(); result.Retried != 0 {
		t.Fatalf("open of a damaged file = %+v; want no retry", result)
	}
	for _, code := range []string{"media_undecodable", "source_disabled", "no_readable_copy"} {
		if sceneOpenRetries(storage.GeneratedAsset{Status: string(storage.GeneratedAssetFailed), Error: storage.JobError{Code: code}}) {
			t.Fatalf("%s would be retried", code)
		}
	}
	if sceneOpenRetries(storage.GeneratedAsset{Status: string(storage.GeneratedAssetFailed),
		AttemptCount: storage.AutomaticPresentationAssetAttemptLimit}) {
		t.Fatal("a failure past the attempt limit would be retried")
	}
}

// Scene-open jobs in flight are bounded: SceneOpenAssetsInFlight
// over the server (counted in storage), SceneOpenAssetsPerAccount per
// account. Past either, an open queues nothing more and the rendition is
// checked again at its next open.
func TestSceneOpenInFlightBoundHolds(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, true)
	fixture.service.sceneOpenAssets.limit = 1
	played := fixture.watched(t, "played.mp4", 'b')
	result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "viewer", played)
	if err != nil || result.Queued != 1 || result.Skipped != "queue_full" {
		t.Fatalf("open at the server bound = %+v, %v; want 1 queued then queue_full", result, err)
	}
	if active, err := fixture.database.CountActiveSceneOpenAssetJobs(context.Background(), 100); err != nil || active != 1 {
		t.Fatalf("active scene-open jobs = %d, %v; want 1", active, err)
	}
	other := fixture.watched(t, "other.mp4", 'c')
	if result, _ := fixture.service.QueueSceneOpenAssets(context.Background(), "someone else", other); result.Queued != 0 ||
		result.Skipped != "queue_full" {
		t.Fatalf("open with the server full = %+v; want queue_full", result)
	}
	if !fixture.service.sceneOpenAssets.claimRendition(other.RenditionID) {
		t.Fatal("a rendition cut short by the bound is not checked again at its next open")
	}

	// An account's bound counts its stored jobs,
	// so it holds across a restart. Four opens of two jobs each reach the
	// account's eight; a new service on the same database still finds the
	// account full, and another account is not.
	fixture.service.sceneOpenAssets.limit = 100
	var opens []SceneOpenAssetRequest
	for index, name := range []string{"a.mp4", "b.mp4", "c.mp4", "d.mp4", "e.mp4"} {
		opens = append(opens, fixture.watched(t, name, byte('e'+index)))
	}
	queued := 0
	for _, open := range opens[:4] {
		result, err := fixture.service.QueueSceneOpenAssets(context.Background(), "busy", open)
		if err != nil {
			t.Fatal(err)
		}
		queued += result.Queued
	}
	if queued != SceneOpenAssetsPerAccount {
		t.Fatalf("one account queued %d jobs; want its bound, %d", queued, SceneOpenAssetsPerAccount)
	}
	restarted, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.SetGeneratedAssetRunner(fixture.runner)
	restarted.sceneOpenAssets.limit = 100
	if result, _ := restarted.QueueSceneOpenAssets(context.Background(), "busy", opens[4]); result.Skipped != "account_full" ||
		result.Queued != 0 {
		t.Fatalf("open after a restart with the account full = %+v; want account_full", result)
	}
	if result, _ := restarted.QueueSceneOpenAssets(context.Background(), "someone else", opens[4]); result.Queued != 2 {
		t.Fatalf("another account's open after the restart = %+v; want its two jobs", result)
	}
}

// A person's request runs ahead of the backlog. The played
// scene's preview and sprite are queued behind an older backlog while
// background work is paused; "Generate selected" (a seek request) and a
// per-output Regenerate both promote the queued job to the interactive lane,
// where it runs at once, and the older backlog stays paused.
func TestAPersonsRequestPromotesQueuedWorkAheadOfAPausedBacklog(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, true, false)
	older := fixture.backlog(t, fixture.watched(t, "older.mp4", 'a'))
	played := fixture.watched(t, "played.mp4", 'b')
	assets := fixture.backlog(t, played)
	fixture.quiet(t, "background work ran while paused")

	preview := sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{RenditionID: played.RenditionID,
		DurationMS: 60_000})[0].parameters
	preview.SceneOpen, preview.Interactive = false, true
	asset, job, created, err := fixture.service.StartSeekAsset(context.Background(), played.LibraryID, StartSeekAssetParams{
		BlobID: played.BlobID, IdempotencyKey: "generate-selected", Kind: preview.Kind, RenditionID: played.RenditionID,
		Width: preview.Width, Height: preview.Height, DurationMS: preview.DurationMS, Interactive: true})
	if err != nil || !created || asset.ID != assets["preview"].ID || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("Generate selected on a queued preview = %+v %t %v; want it promoted", job, created, err)
	}
	if _, job, created, err := fixture.service.RegenerateThumbnail(context.Background(), played.LibraryID,
		assets["sprite"].ID, "regenerate-sprite"); err != nil || !created || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("Regenerate on a queued sprite = %+v %t %v; want it promoted", job, created, err)
	}
	ran := fixture.await(t, 3) // preview, sprite, then the sprite's manifest at the sprite's priority
	if !slices.Contains(ran, assets["preview"].ID) || !slices.Contains(ran, assets["sprite"].ID) {
		t.Fatalf("ran %v; want the promoted preview and sprite", ran)
	}
	fixture.quiet(t, "the paused backlog ran after the promotion")
	for kind, asset := range older {
		if fixture.runner.ranAsset(asset.ID) {
			t.Fatalf("the older backlog's %s ran while paused", kind)
		}
	}
}

// spriteManifest returns the played rendition's seek manifest job request.
func (fixture sceneOpenAssetFixture) manifest(t *testing.T, played SceneOpenAssetRequest,
	sprite storage.GeneratedAsset) (storage.GeneratedAsset, storage.Job) {
	t.Helper()
	asset, job, _, err := fixture.database.RequestSeekAsset(context.Background(), played.LibraryID, played.BlobID,
		"presentation-vtt-"+played.RenditionID, storage.SeekAssetParameters{Kind: storage.SeekAssetVTT,
			RenditionID: played.RenditionID, SpriteAssetID: sprite.ID})
	if err != nil {
		t.Fatal(err)
	}
	return asset, job
}

// finishSprite completes a sprite and finishes its job, as a run does
// before spriteReady.
func (fixture sceneOpenAssetFixture) finishSprite(t *testing.T, asset storage.GeneratedAsset, job storage.Job) storage.Job {
	t.Helper()
	ctx := context.Background()
	claimed, err := fixture.database.ClaimJob(ctx, job.ID, "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.CompleteGeneratedAsset(ctx, asset.ID, job.ID, asset.ID+".jpg", strings.Repeat("a", 64), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.FinishJob(ctx, job.ID, storage.FinishJobParams{WorkerID: "test-worker",
		Status: storage.JobSucceeded, Result: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	return claimed
}

// A scene open's sprite gets its seek manifest through
// the same bounds, on the sprite's account. With the server's bound full the
// finished sprite queues no manifest past it; with room, the manifest is a
// scene-open job of the sprite's account, counted like any other.
func TestASceneOpenSpritesManifestIsBoundedAndOnItsAccount(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	played := fixture.watched(t, "played.mp4", 'b')
	sprite := sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{RenditionID: played.RenditionID,
		DurationMS: 60_000})[1].parameters
	sprite.SceneOpenAccount = "viewer"
	asset, job, _, err := fixture.database.RequestSeekAsset(ctx, played.LibraryID, played.BlobID, "sprite", sprite)
	if err != nil {
		t.Fatal(err)
	}
	job = fixture.finishSprite(t, asset, job)
	fixture.service.sceneOpenAssets.limit = 1
	// Parked before the blocking open, so the blocker's job keeps the bound
	// full: set after its run started, the runner could already have read it
	// and finished the job, freeing the bound.
	fixture.runner.park = true
	blocker := fixture.watched(t, "blocker.mp4", 'c')
	if result, _ := fixture.service.QueueSceneOpenAssets(ctx, "someone else", blocker); result.Queued != 1 {
		t.Fatalf("blocking open = %+v", result)
	}
	fixture.await(t, 1)
	fixture.service.spriteReady(job, asset.ID)
	manifest, manifestJob := fixture.manifest(t, played, asset)
	if storage.JobRequestSceneOpen(string(manifestJob.RequestJSON)) {
		t.Fatalf("a manifest was queued at scene-open priority past the full bound: %+v", manifestJob)
	}
	_ = manifest
	fixture.service.sceneOpenAssets.limit = 100
	second := fixture.watched(t, "second.mp4", 'd')
	secondSprite := sprite
	secondSprite.RenditionID = second.RenditionID
	asset, job, _, err = fixture.database.RequestSeekAsset(ctx, second.LibraryID, second.BlobID, "sprite-2", secondSprite)
	if err != nil {
		t.Fatal(err)
	}
	job = fixture.finishSprite(t, asset, job)
	before, _ := fixture.database.CountActiveSceneOpenAssetJobsForAccount(ctx, "viewer", 100)
	fixture.service.spriteReady(job, asset.ID)
	_, secondManifest := fixture.manifest(t, second, asset)
	if !storage.JobRequestSceneOpen(string(secondManifest.RequestJSON)) ||
		storage.JobRequestSceneOpenAccount(string(secondManifest.RequestJSON)) != "viewer" {
		t.Fatalf("manifest job = %s; want scene-open on the sprite's account", secondManifest.RequestJSON)
	}
	if after, _ := fixture.database.CountActiveSceneOpenAssetJobsForAccount(ctx, "viewer", 100); after != before+1 {
		t.Fatalf("the account's scene-open jobs went %d -> %d; want the manifest counted", before, after)
	}
}

// A manifest that already exists, stale, is repaired
// at its sprite's priority. Background work is paused: a scene open's or a
// person's sprite must still get its timing now, not behind the pause.
func TestAnExistingStaleManifestKeepsItsSpritesPriority(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name   string
		person bool
	}{{"scene open", false}, {"person", true}} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newSceneOpenAssetFixture(t, true, false)
			played := fixture.watched(t, "played.mp4", 'b')
			sprite := sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{RenditionID: played.RenditionID,
				DurationMS: 60_000})[1].parameters
			sprite.SceneOpen, sprite.SceneOpenAccount, sprite.Interactive = !test.person, "viewer", test.person
			first, firstJob, _, err := fixture.database.RequestSeekAsset(ctx, played.LibraryID, played.BlobID, "sprite", sprite)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.ClaimGeneratedAsset(ctx, first.ID, firstJob.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.CompleteGeneratedAsset(ctx, first.ID, firstJob.ID, "s.jpg", strings.Repeat("a", 64), 10); err != nil {
				t.Fatal(err)
			}
			// The manifest exists from before and went stale with a sprite
			// regeneration: it is not created again, only repaired.
			manifest, manifestJob := fixture.manifest(t, played, first)
			if _, err := fixture.database.ClaimGeneratedAsset(ctx, manifest.ID, manifestJob.ID); err != nil {
				t.Fatal(err)
			}
			if err := fixture.database.FailGeneratedAsset(ctx, manifest.ID, manifestJob.ID, "generated_asset_failed",
				"failed"); err != nil {
				t.Fatal(err)
			}
			fixture.service.spriteReady(firstJob, first.ID)
			ran := fixture.await(t, 1)
			if ran[0] != manifest.ID {
				t.Fatalf("ran %v; want the existing manifest repaired through the pause", ran)
			}
		})
	}
}

// A frame-grab scene cover is a last resort for when
// the metadata agents have none, not part of making a scene watchable. A
// scene open of a scene without a cover queues the preview and sprite only;
// and an automatic cover queued behind the backlog stays on its background
// job. The background presentation walk still asks for the cover.
func TestASceneOpenNeverAsksForACover(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, false)
	uncovered := fixture.watched(t, "uncovered.mp4", 'u')
	if result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", uncovered); err != nil || result.Queued != 2 {
		t.Fatalf("open = %+v, %v; want the preview and sprite only", result, err)
	}
	ran := fixture.await(t, 3) // preview, sprite, then the sprite's manifest
	fixture.quiet(t, "a scene open ran a fourth job")
	for _, assetID := range ran {
		if asset, err := fixture.database.GetGeneratedAsset(ctx, uncovered.LibraryID, assetID); err != nil ||
			asset.Type == "thumbnail" {
			t.Fatalf("a scene open ran %+v, %v; want no cover", asset, err)
		}
	}

	pending := fixture.watched(t, "pending.mp4", 'q')
	recipe, err := fixture.database.ResolveArtworkRecipe(ctx, pending.LibraryID, storage.ArtworkTargetScene,
		pending.SceneID, string(storage.ArtworkRoleCover))
	if err != nil {
		t.Fatal(err)
	}
	cover, coverJob, _, err := fixture.database.RequestThumbnail(ctx, pending.LibraryID, recipe.BlobID,
		"presentation-artwork-"+pending.SceneID, storage.ThumbnailParameters{Width: recipe.Width,
			Height: recipe.Height, TimestampMS: recipe.TimestampMS, RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.BindArtwork(ctx, recipe, cover.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
	if result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", pending); err != nil || result.Queued != 2 {
		t.Fatalf("open with a pending cover = %+v, %v; want the preview and sprite only", result, err)
	}
	if after, err := fixture.database.GetGeneratedAsset(ctx, pending.LibraryID, cover.ID); err != nil ||
		after.JobID != coverJob.ID || after.Status != string(storage.GeneratedAssetPending) {
		t.Fatalf("pending cover after the open = %+v, %v; want it on its background job %s", after, err, coverJob.ID)
	}
}

// Recovery lists a person's requests and scene opens'
// jobs apart. After a restart with six older scene-open jobs queued and one
// newer person's request, the person's job is launched: the older scene
// opens no longer fill the window it was read through.
func TestRecoveryLaunchesAPersonsRequestBehindOlderSceneOpens(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, true)
	for index, name := range []string{"a.mp4", "b.mp4", "c.mp4"} {
		open := fixture.watched(t, name, byte('e'+index))
		for _, seek := range sceneOpenSeekRequests(storage.PresentationAssetRepairTarget{RenditionID: open.RenditionID,
			DurationMS: 60_000}) {
			seek.parameters.SceneOpenAccount = "viewer"
			if _, _, _, err := fixture.database.RequestSeekAsset(ctx, open.LibraryID, open.BlobID, seek.key,
				seek.parameters); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	person := fixture.watched(t, "person.mp4", 'p')
	_, personJob, _, err := fixture.database.RequestThumbnail(ctx, person.LibraryID, person.BlobID, "person",
		storage.ThumbnailParameters{Width: 320, Height: 180, RecipeVersion: "scene-current-frame-v1", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.SetGeneratedAssetRunner(fixture.runner)
	if err := restarted.launchRunnable(ctx, nil); err != nil {
		t.Fatal(err)
	}
	restarted.mutex.Lock()
	_, launched := restarted.active[personJob.ID]
	restarted.mutex.Unlock()
	if !launched {
		t.Fatal("recovery did not launch the person's request behind older scene-open jobs")
	}
}

func TestSceneOpenQueuesCurrentPreviewWhenTheOnlyMontageUsesAnOlderWindow(t *testing.T) {
	for _, status := range []storage.GeneratedAssetStatus{storage.GeneratedAssetFailed,
		storage.GeneratedAssetStale, storage.GeneratedAssetReady} {
		t.Run(string(status), func(t *testing.T) {
			ctx := context.Background()
			fixture := newSceneOpenAssetFixture(t, true, true)
			played := fixture.watched(t, "played.mp4", 'b')
			params := storage.SeekAssetParameters{Kind: storage.SeekAssetPreview, RenditionID: played.RenditionID,
				Width: 320, Height: 180, DurationMS: 10_000}
			old, job, _, err := fixture.database.RequestSeekAsset(ctx, played.LibraryID, played.BlobID, "old-preview", params)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.ClaimGeneratedAsset(ctx, old.ID, job.ID); err != nil {
				t.Fatal(err)
			}
			if status == storage.GeneratedAssetFailed {
				if err := fixture.database.FailGeneratedAsset(ctx, old.ID, job.ID, "media_decode_failed", "failed"); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := fixture.database.CompleteGeneratedAsset(ctx, old.ID, job.ID, old.ID+".mp4",
					strings.Repeat("c", 64), 10); err != nil {
					t.Fatal(err)
				}
			}
			if status == storage.GeneratedAssetStale {
				// Lose the last readable copy, then restore the original bytes.
				now := time.Now()
				for _, digest := range []byte{'c', 'b'} {
					now = now.Add(time.Second)
					if err := fixture.database.CommitObservedFiles(ctx, []storage.ObservedFile{{
						LibraryID: played.LibraryID, SourceID: fixture.source.ID, RelativePath: "played.mp4",
						SHA256: strings.Repeat(string(digest), 64), Size: 100, ModifiedAt: now, ObservedAt: now,
					}}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if old := fixture.asset(t, old.ID); old.Status != string(status) {
				t.Fatalf("old preview is %s, want %s", old.Status, status)
			}
			sampling := storage.PreviewSampling{Start: storage.PreviewSkip{Unit: storage.PreviewSkipPercent, Value: 20},
				End: storage.PreviewSkip{Unit: storage.PreviewSkipSeconds, Value: 1}}
			if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard", Paused: true, PreviewSampling: &sampling}); err != nil {
				t.Fatal(err)
			}
			if result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", played); err != nil || result.Queued != 2 {
				t.Fatalf("scene open = %+v, %v; want a preview and a sprite", result, err)
			}
			pending, err := fixture.database.ListGeneratedAssets(ctx, played.LibraryID, storage.GeneratedAssetPending, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, asset := range pending {
				if asset.Type != string(storage.SeekAssetPreview) || asset.ID == old.ID {
					continue
				}
				queued, err := fixture.database.GetJob(ctx, played.LibraryID, asset.JobID)
				if err != nil || !storage.JobRequestSceneOpen(string(queued.RequestJSON)) {
					t.Fatalf("preview repair is missing scene-open priority: %+v, %v", queued, err)
				}
				return
			}
			t.Fatalf("no current montage was queued: %+v", pending)
		})
	}
}

func TestViewedPreviewsLeavePlaybackCapacity(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenAssetFixture(t, true, true)
	var cards []storage.GeneratedAsset
	cardRequests := make(map[string]SceneOpenAssetRequest)
	libraries := make([]string, 0, 4)
	for library := range 4 {
		cardFixture := fixture
		if library > 0 {
			libraryRecord, err := fixture.database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: fmt.Sprintf("Cards %d", library)})
			if err != nil {
				t.Fatal(err)
			}
			source, err := fixture.database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{
				LibraryID: libraryRecord.ID, Name: fmt.Sprintf("Card media %d", library), Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			cardFixture.library, cardFixture.source = libraryRecord, source
		}
		libraries = append(libraries, cardFixture.library.ID)
		names := []string{"card-a.mp4", "card-b.mp4"}
		if library == 0 {
			names = append(names, "card-c.mp4")
		}
		for _, name := range names {
			card := cardFixture.watched(t, name, "012345678"[len(cards)])
			params := automaticPreviewRequest(storage.SeekAssetPreview, card.RenditionID, 60_000, StereoPreviewSettings{})
			asset, job, _, err := fixture.database.RequestSeekAsset(ctx, card.LibraryID, card.BlobID, params.key, params.parameters)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.CompleteGeneratedAsset(ctx, asset.ID, job.ID, asset.ID+".mp4",
				strings.Repeat("c", 64), 10); err != nil {
				t.Fatal(err)
			}
			cards = append(cards, asset)
			cardRequests[card.BlobID] = card
		}
	}
	sampling := storage.PreviewSampling{Start: storage.PreviewSkip{Unit: storage.PreviewSkipPercent, Value: 20},
		End: storage.PreviewSkip{Unit: storage.PreviewSkipSeconds, Value: 1}}
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{
		Mode: "standard", Paused: true, PreviewSampling: &sampling,
	}); err != nil {
		t.Fatal(err)
	}
	for _, card := range cards {
		// Repeat delivery of the old file while its replacement is in flight.
		for range 2 {
			if err := fixture.service.QueueViewedPreview(ctx, card.LibraryID, card.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Keep viewed replacements running or queued while playback asks for its assets.
	viewed := fixture.await(t, 1)[0]
	pending := make(map[string]storage.GeneratedAsset)
	viewedPreviewRan := false
	for _, libraryID := range libraries {
		assets, err := fixture.database.ListGeneratedAssets(ctx, libraryID, storage.GeneratedAssetPending, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(assets) > 2 || (libraryID == fixture.library.ID && len(assets) != 2) {
			t.Fatalf("library has %d in-flight card replacements; want a cap of two", len(assets))
		}
		for _, asset := range assets {
			pending[asset.JobID] = asset
			if asset.ID == viewed && asset.Type == string(storage.SeekAssetPreview) {
				viewedPreviewRan = true
			}
		}
	}
	if !viewedPreviewRan {
		t.Fatalf("card started asset %s outside the pending previews", viewed)
	}
	if len(pending) != 4 {
		t.Fatalf("server has %d in-flight card replacements; want a cap of four", len(pending))
	}
	played := fixture.watched(t, "playback.mp4", 'e')
	result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", played)
	if err != nil || result.Queued != 2 || result.Skipped != "" {
		t.Fatalf("playback with card replacements pending = %+v, %v; want a preview and a sprite", result, err)
	}
	kinds := map[string]bool{}
	for _, id := range fixture.await(t, 2) {
		asset := fixture.asset(t, id)
		if asset.BlobID != played.BlobID {
			t.Fatalf("asset %s ran while playback was waiting", id)
		}
		kinds[asset.Type] = true
	}
	if !kinds[string(storage.SeekAssetPreview)] || !kinds[string(storage.SeekAssetSprite)] {
		t.Fatalf("playback ran %v; want a preview and a sprite", kinds)
	}

	// The third card in the first library still needs a replacement: playback
	// can ask for it while the other two replacements occupy that library's slots.
	third := cardRequests[cards[2].BlobID]
	if result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", third); err != nil || result.Queued != 2 {
		t.Fatalf("playback in a full card library = %+v, %v; want a replacement and a sprite", result, err)
	}

	// Recovery can still see the waiting card jobs. Playback can promote one
	// of them while the card worker is busy and reuse its pending asset.
	waiting, err := fixture.database.ListRunnableGeneratedAssetJobs(ctx, storage.GeneratedAssetJobLaneViewedPreview, 10)
	if err != nil || len(waiting) != 3 {
		t.Fatalf("runnable card replacements = %d, %v; want three while the worker is busy", len(waiting), err)
	}
	original := pending[waiting[0].ID]
	card := cardRequests[original.BlobID]
	if result, err := fixture.service.QueueSceneOpenAssets(ctx, "viewer", card); err != nil || result.Queued != 2 {
		t.Fatalf("playback with a waiting card replacement = %+v, %v; want promotion and a sprite", result, err)
	}
	promoted, err := fixture.database.GetGeneratedAsset(ctx, card.LibraryID, original.ID)
	if err != nil || promoted.JobID == original.JobID {
		t.Fatalf("card replacement kept job %q after playback; got %q, %v", original.JobID, promoted.JobID, err)
	}
}
