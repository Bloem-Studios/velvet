package jobs

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

var (
	stashV0311Recipe = storage.PHashRecipe{AlgorithmVersion: storage.FingerprintPHashVersionStashV0311,
		GeneratorVersion: "stash-video-phash-v1"}
	stashV0320Recipe = storage.PHashRecipe{AlgorithmVersion: storage.FingerprintPHashVersion,
		GeneratorVersion: "stash-video-phash-v2"}
)

// completingRunner stores a Stash v0.32.0 pHash for each fingerprint job and
// records how many backfill jobs ran at once.
type completingRunner struct {
	parkedAssetRunner
	database          *storage.Database
	backfill          map[string]bool
	running, maxSeen  *atomic.Int64
	backfillCompleted *atomic.Int64
}

func (runner completingRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	work, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID)
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	backfill := runner.backfill[work.Asset.BlobID]
	if backfill {
		now := runner.running.Add(1)
		for seen := runner.maxSeen.Load(); now > seen && !runner.maxSeen.CompareAndSwap(seen, now); seen = runner.maxSeen.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		defer runner.running.Add(-1)
	}
	asset, err := runner.database.CompleteGeneratedAssetWithFingerprints(ctx, assetID, jobID, assetID+".json",
		strings.Repeat("f", 64), 10, work.Asset.BlobID, []storage.MediaFingerprintInput{{
			Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: stashV0320Recipe.AlgorithmVersion,
			Value: "00000000000000ff", DurationMS: 60_000}})
	if err == nil && backfill {
		runner.backfillCompleted.Add(1)
	}
	return asset, err
}

// TestPHashBackfillIsPacedInItsOwnLane stores Stash v0.31.1 pHashes for a
// library, adopts the v0.32.0 recipe and runs the pipeline. Videos with no
// pHash are queued at once in the fingerprint lane; videos that only need
// their pHash recomputed go to the backfill lane, never more than its queue
// bound queued and its limit running, and the backfill reaches every one.
func TestPHashBackfillIsPacedInItsOwnLane(t *testing.T) {
	ctx := context.Background()
	storage.OverridePHashRecipesForTest(t, stashV0311Recipe)
	fixture := newPipelineFixture(t)
	stored := map[string]bool{}
	for index := range 12 {
		blobID, _ := fixture.addNamedVideo(t, "stored-"+strings.Repeat("x", index+1)+".mp4")
		if err := fixture.database.UpsertMediaFingerprints(ctx, blobID, []storage.MediaFingerprintInput{{
			Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: stashV0311Recipe.AlgorithmVersion,
			Value: "00000000000000ff", DurationMS: 60_000}}); err != nil {
			t.Fatal(err)
		}
		stored[blobID] = true
	}
	fresh := map[string]string{}
	for _, name := range []string{"new-a.mp4", "new-b.mp4"} {
		blobID, renditionID := fixture.addNamedVideo(t, name)
		fresh[blobID] = renditionID
	}
	storage.OverridePHashRecipesForTest(t, stashV0320Recipe, stashV0311Recipe)

	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	var running, maxSeen, completed atomic.Int64
	service.SetGeneratedAssetRunner(completingRunner{database: fixture.database, backfill: stored,
		running: &running, maxSeen: &maxSeen, backfillCompleted: &completed})
	service.SetPHashBackfill(2, 1, nil)
	t.Cleanup(func() { _ = service.Close() })
	bound := service.phashBackfillQueueBound()
	if bound != 4 {
		t.Fatalf("backfill queue bound = %d, want twice the idle workers", bound)
	}
	// The first pass queues both new videos in the fingerprint lane.
	if err := service.scheduleMissingMediaFingerprints(ctx); err != nil {
		t.Fatal(err)
	}
	for blobID, renditionID := range fresh {
		asset, job, created, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blobID,
			"verify-"+blobID, storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint,
				RenditionID: renditionID, IntervalMS: 10_000})
		if err != nil || created {
			t.Fatalf("a video with no pHash was not queued at once: created=%t err=%v", created, err)
		}
		if storage.JobRequestPHashBackfill(string(job.RequestJSON)) || workerLaneForAsset(job, asset) != laneFingerprint {
			t.Fatalf("a first pHash went to the backfill lane: %s", job.RequestJSON)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for completed.Load() < int64(len(stored)) {
		if time.Now().After(deadline) {
			t.Fatalf("backfill completed %d of %d blobs", completed.Load(), len(stored))
		}
		active, err := fixture.database.CountActivePHashBackfillJobs(ctx, 500)
		if err != nil || active > bound {
			t.Fatalf("%d active backfill jobs, %v; bound %d", active, err, bound)
		}
		if err := service.scheduleMissingMediaFingerprints(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if seen := maxSeen.Load(); seen < 1 || seen > 2 {
		t.Fatalf("%d backfill jobs ran at once, want at most the idle limit 2", seen)
	}
	for blobID := range stored {
		rows, err := fixture.database.ListMediaFingerprints(ctx, blobID)
		if err != nil || len(rows) != 2 {
			t.Fatalf("blob %s fingerprints = %#v, %v; want the old row kept beside the new one", blobID, rows, err)
		}
	}
}

// TestPHashBackfillConcurrencyFollowsStreaming runs as many backfill jobs as
// the idle limit allows while nobody streams, holds new ones to the streaming
// limit while anyone does, and never stops a running one.
func TestPHashBackfillConcurrencyFollowsStreaming(t *testing.T) {
	service, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var streaming atomic.Bool
	service.SetPHashBackfill(3, 1, streaming.Load)
	if cap(service.phashBackfillWorkers) != 3 {
		t.Fatalf("backfill pool = %d, want the idle limit", cap(service.phashBackfillWorkers))
	}
	acquire := func(jobID string, within time.Duration) (func(), bool) {
		ctx, cancel := context.WithTimeout(context.Background(), within)
		defer cancel()
		return service.awaitPHashBackfillSlot(ctx, jobID)
	}
	var releases []func()
	for index := range 3 {
		release, ok := acquire("idle", 100*time.Millisecond)
		if !ok {
			t.Fatalf("idle backfill job %d waited", index)
		}
		releases = append(releases, release)
	}
	if _, ok := acquire("fourth", 50*time.Millisecond); ok {
		t.Fatal("a fourth backfill job ran beyond the idle limit")
	}
	streaming.Store(true)
	releases[0]()
	waiting := make(chan bool, 1)
	go func() {
		release, ok := acquire("streaming", 3*time.Second)
		if ok {
			release()
		}
		waiting <- ok
	}()
	deadline := time.Now().Add(time.Second)
	for service.DeferralReason("streaming") == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reason := service.DeferralReason("streaming"); reason != "pHash backfill runs 1 at a time while media is streaming." {
		t.Fatalf("deferral while streaming = %q", reason)
	}
	// Two backfill jobs still run; neither is interrupted. Once one is left
	// the streaming limit is still full, and once none is left one starts.
	releases[1]()
	select {
	case <-waiting:
		t.Fatal("a backfill job started while the streaming limit was full")
	case <-time.After(200 * time.Millisecond):
	}
	releases[2]()
	if ok := <-waiting; !ok {
		t.Fatal("a backfill job did not start once the streaming limit had room")
	}

	paused, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	paused.SetPHashBackfill(2, 0, func() bool { return true })
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	go func() {
		time.Sleep(200 * time.Millisecond)
		if reason := paused.DeferralReason("paused"); reason != "pHash backfill is paused while media is streaming." {
			t.Errorf("deferral with no streaming workers = %q", reason)
		}
	}()
	if _, ok := paused.awaitPHashBackfillSlot(ctx, "paused"); ok {
		t.Fatal("a backfill job started while streaming with no streaming workers")
	}
}

func TestPHashBackfillLaneHasTheLowestPermit(t *testing.T) {
	if lanePHashBackfill.permitWork() != processing.Backfill || lanePHashBackfill.interactive() {
		t.Fatalf("backfill lane permit = %v", lanePHashBackfill.permitWork())
	}
	fingerprint := storage.GeneratedAsset{Type: string(storage.SeekAssetFingerprint)}
	for request, want := range map[string]workerLane{
		`{"assetId":"a","phashBackfill":true}`:                    lanePHashBackfill,
		`{"assetId":"a"}`:                                         laneFingerprint,
		`{"assetId":"a","interactive":true,"phashBackfill":true}`: laneInteractiveAsset,
	} {
		if got := workerLaneForAsset(storage.Job{RequestJSON: []byte(request)}, fingerprint); got != want {
			t.Errorf("%s lane = %d, want %d", request, got, want)
		}
	}
	sprite := storage.GeneratedAsset{Type: string(storage.SeekAssetSprite)}
	if got := workerLaneForAsset(storage.Job{RequestJSON: []byte(`{"phashBackfill":true}`)}, sprite); got != laneSprite {
		t.Errorf("a sprite with a backfill marker went to lane %d", got)
	}
}

// TestPHashBackfillRechecksStreamingAfterAdmission starts playback while a
// backfill job waits for resource admission. Once admitted it must see the
// streaming limit is full, give back what it holds, and wait without a
// permit until a backfill slot frees.
func TestPHashBackfillRechecksStreamingAfterAdmission(t *testing.T) {
	service, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var streaming, admitted atomic.Bool
	service.SetPHashBackfill(2, 1, streaming.Load)
	service.SetBackgroundAdmission(func(context.Context) string {
		if admitted.Load() {
			return ""
		}
		return "Background work deferred: cpu stall time 30.0% (limit 20.0%)."
	}, 10*time.Millisecond)
	plan := runPlan{lane: lanePHashBackfill, admission: admitWhenResourcesAllow, work: processing.Backfill}
	releaseFirst, ok := service.awaitPHashBackfillSlot(context.Background(), "first")
	if !ok {
		t.Fatal("first backfill job did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan func(), 1)
	go func() {
		release, ok := service.admitRun(ctx, plan, "second")
		if ok {
			result <- release
		} else {
			result <- nil
		}
	}()
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(service.DeferralReason("second"), "stall") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Playback starts while the job waits for admission, then admission opens.
	streaming.Store(true)
	admitted.Store(true)
	select {
	case release := <-result:
		if release != nil {
			release()
		}
		t.Fatal("a backfill job ran past the streaming limit it waited out")
	case <-time.After(300 * time.Millisecond):
	}
	if reason := service.DeferralReason("second"); reason != "pHash backfill runs 1 at a time while media is streaming." {
		t.Fatalf("deferral after the recheck = %q", reason)
	}
	service.mutex.Lock()
	running := service.phashBackfillRunning
	service.mutex.Unlock()
	if running != 1 {
		t.Fatalf("%d backfill slots held while the second job waits, want only the first's", running)
	}
	releaseFirst()
	select {
	case release := <-result:
		if release == nil {
			t.Fatal("the second backfill job never started")
		}
		release()
	case <-time.After(3 * time.Second):
		t.Fatal("the second backfill job did not start once a slot freed")
	}
}
