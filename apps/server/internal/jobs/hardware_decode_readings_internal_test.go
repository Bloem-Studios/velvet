package jobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// pausedHardwareRunner reports hardware decoding paused after a stall.
type pausedHardwareRunner struct {
	idleAssetRunner
	status string
}

func (runner pausedHardwareRunner) HardwareDecodeStatus() string { return runner.status }

// TestResourceReadingsShowPausedHardwareDecoding puts the runner's paused
// hardware decoding beside the worker's resource readings, where an operator
// sees the io stall time a wedged GPU decode causes.
func TestResourceReadingsShowPausedHardwareDecoding(t *testing.T) {
	paused := "Hardware decoding paused: a GPU decode stalled."
	service := &Service{generatedAssets: pausedHardwareRunner{status: paused}}
	service.SetResourceReadings([]string{"io stall time (container): 88.6%"})
	if got := service.ResourceReadings(); !slices.Equal(got, []string{"io stall time (container): 88.6%", paused}) {
		t.Fatalf("readings = %q", got)
	}
	service.generatedAssets = pausedHardwareRunner{}
	if got := service.ResourceReadings(); !slices.Equal(got, []string{"io stall time (container): 88.6%"}) {
		t.Fatalf("readings with hardware decoding available = %q", got)
	}
	service.generatedAssets = idleAssetRunner{}
	if got := service.ResourceReadings(); len(got) != 1 {
		t.Fatalf("readings from a runner without hardware status = %q", got)
	}
}

// softwareRetryRunner ends the first run of any asset as the generated-asset
// service ends a GPU-admitted pHash attempt that must not decode in
// software (RunError.SoftwareRetry), and completes every later run, with
// complete when set. It records, per run, whether the GPU was offered and
// whether the job held a software fingerprint slot.
type softwareRetryRunner struct {
	idleAssetRunner
	database *storage.Database
	slots    chan struct{}
	hardware atomic.Bool
	ended    atomic.Bool
	// always ends every run, not only the first.
	always   bool
	complete func(context.Context, string, string) (storage.GeneratedAsset, error)

	mu           sync.Mutex
	runs         map[string][]softwareRetryRun
	stalledAsset string
}

type softwareRetryRun struct{ hardwareOffered, holdsSoftwareSlot bool }

func (runner *softwareRetryRunner) FingerprintHardwareReady(context.Context) bool {
	return runner.hardware.Load()
}

func (runner *softwareRetryRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	runner.mu.Lock()
	if runner.runs == nil {
		runner.runs = make(map[string][]softwareRetryRun)
	}
	runner.runs[assetID] = append(runner.runs[assetID], softwareRetryRun{hardwareOffered: runner.hardware.Load(),
		holdsSoftwareSlot: runner.slots != nil && len(runner.slots) > 0})
	runner.mu.Unlock()
	if runner.ended.CompareAndSwap(false, true) || runner.always {
		runner.mu.Lock()
		runner.stalledAsset = assetID
		runner.mu.Unlock()
		if _, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
			return storage.GeneratedAsset{}, err
		}
		if err := runner.database.FailGeneratedAsset(ctx, assetID, jobID, "hardware_unsupported",
			storage.GeneratedAssetFailureMessage("hardware_unsupported")); err != nil {
			return storage.GeneratedAsset{}, err
		}
		return storage.GeneratedAsset{}, &generatedassets.RunError{Code: "hardware_unsupported", Retryable: true,
			SoftwareRetry: true, Cause: errors.New("the GPU cannot decode this source")}
	}
	if runner.complete != nil {
		return runner.complete(ctx, assetID, jobID)
	}
	if _, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
		return storage.GeneratedAsset{}, err
	}
	if err := runner.database.StartGeneratedAssetAttempt(ctx, assetID, jobID, "test", "test:software"); err != nil {
		return storage.GeneratedAsset{}, err
	}
	return runner.database.CompleteGeneratedAsset(ctx, assetID, jobID, assetID+".bin", strings.Repeat("a", 64), 1)
}

// TestSoftwareRetryTakesASoftwareSlotWhileTheGPUIsOffered ends a GPU
// fingerprint attempt that would otherwise have decoded in software, for a
// reason that leaves the GPU offered (an unsupported source): the retry must
// still be admitted to a software slot, or it would be admitted to the GPU
// again and never reach software. The end-to-end deadlock regression, through
// the real generated-asset service, is in
// internal/generatedassets/software_slot_deadlock_test.go.
func TestSoftwareRetryTakesASoftwareSlotWhileTheGPUIsOffered(t *testing.T) {
	ctx := context.Background()
	fixture := newBackfillFixture(t)
	blobID, renditionID := fixture.addVideo(t, "a.mp4", 'a', 60000)
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blobID, "retry-"+blobID,
		storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint, RenditionID: renditionID, IntervalMS: 10000})
	if err != nil {
		t.Fatal(err)
	}
	runner := &softwareRetryRunner{database: fixture.database, slots: service.softwareFingerprintWorkers}
	runner.hardware.Store(true)
	service.SetGeneratedAssetRunner(runner)
	service.launch(job)
	deadline := time.Now().Add(20 * time.Second)
	for {
		current, err := fixture.database.GetGeneratedAsset(ctx, fixture.library.ID, asset.ID)
		if err == nil && current.Status == string(storage.GeneratedAssetReady) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("asset = %#v, %v; want ready after a software retry", current, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if got := runner.runs[asset.ID]; !slices.Equal(got, []softwareRetryRun{{true, false}, {true, true}}) {
		t.Fatalf("runs = %+v, want a GPU run, then a retry holding a software slot while the GPU is offered", got)
	}
	requireNoSoftwareRetries(t, service, "after success")
}

func requireNoSoftwareRetries(t *testing.T, service *Service, when string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		service.mutex.Lock()
		left := len(service.softwareRetries)
		service.mutex.Unlock()
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d software retry requests left %s", left, when)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSoftwareRetryRequestsEndWithTheJob: a software retry request is
// consumed when the job is claimed, kept by a run that ends before that, and
// dropped when the job fails terminally or is cancelled.
func TestSoftwareRetryRequestsEndWithTheJob(t *testing.T) {
	ctx := context.Background()
	fixture := newBackfillFixture(t)
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	request := func(name string, digit byte) (storage.GeneratedAsset, storage.Job) {
		blobID, renditionID := fixture.addVideo(t, name, digit, 60000)
		asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blobID, "retry-"+blobID,
			storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint, RenditionID: renditionID, IntervalMS: 10000})
		if err != nil {
			t.Fatal(err)
		}
		return asset, job
	}
	runner := &softwareRetryRunner{database: fixture.database, always: true}
	runner.hardware.Store(true)
	service.SetGeneratedAssetRunner(runner)

	// Every attempt ends for a software retry until the last, which fails.
	failing, job := request("failing.mp4", 'f')
	service.launch(job)
	deadline := time.Now().Add(20 * time.Second)
	for {
		current, err := fixture.database.GetGeneratedAsset(ctx, fixture.library.ID, failing.ID)
		if err == nil && current.Status == string(storage.GeneratedAssetFailed) {
			if final, err := fixture.database.GetJob(ctx, fixture.library.ID, job.ID); err == nil &&
				final.Status == storage.JobFailed {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("asset = %#v, %v; want a terminal failure", current, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	requireNoSoftwareRetries(t, service, "after a terminal failure")

	// A run that ends before claiming keeps the request for the next run.
	_, job = request("waiting.mp4", 'w')
	for range cap(service.fingerprintWorkers) {
		service.fingerprintWorkers <- struct{}{}
	}
	service.requestSoftwareRetry(job.ID)
	service.launch(job)
	service.mutex.Lock()
	stop := service.active[job.ID]
	service.mutex.Unlock()
	stop()
	for {
		service.mutex.Lock()
		_, running := service.active[job.ID]
		service.mutex.Unlock()
		if !running {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for range cap(service.fingerprintWorkers) {
		<-service.fingerprintWorkers
	}
	if !service.softwareRetryRequested(job.ID) {
		t.Fatal("a run that ended before claiming the job dropped its software retry request")
	}

	// Cancelling the queued job drops it.
	if _, err := service.Cancel(ctx, fixture.library.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	requireNoSoftwareRetries(t, service, "after a cancellation")

	// A request registered after the job was cancelled, when the cancel
	// had already dropped the entry, is dropped by the run that then loses
	// its claim.
	_, job = request("orphan.mp4", 'o')
	if _, err := fixture.database.RequestJobCancellation(ctx, fixture.library.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	service.requestSoftwareRetry(job.ID)
	service.launch(job)
	requireNoSoftwareRetries(t, service, "after a run lost its claim on a cancelled job")
}

// TestStalledBackfillPHashIsRetriedAtOnce ends a pHash backfill attempt on
// the GPU: the job is retried at once, with no repair backoff, and the
// backfill completes.
func TestStalledBackfillPHashIsRetriedAtOnce(t *testing.T) {
	ctx := context.Background()
	storage.OverridePHashRecipesForTest(t, stashV0311Recipe)
	fixture := newPipelineFixture(t)
	blobID, _ := fixture.addNamedVideo(t, "stored.mp4")
	if err := fixture.database.UpsertMediaFingerprints(ctx, blobID, []storage.MediaFingerprintInput{{
		Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: stashV0311Recipe.AlgorithmVersion,
		Value: "00000000000000ff", DurationMS: 60_000}}); err != nil {
		t.Fatal(err)
	}
	storage.OverridePHashRecipesForTest(t, stashV0320Recipe, stashV0311Recipe)
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	var running, maxSeen, completed atomic.Int64
	completing := completingRunner{database: fixture.database, backfill: map[string]bool{blobID: true},
		running: &running, maxSeen: &maxSeen, backfillCompleted: &completed}
	runner := &softwareRetryRunner{database: fixture.database, complete: completing.Run}
	runner.hardware.Store(true)
	service.SetGeneratedAssetRunner(runner)
	service.SetPHashBackfill(1, 1, nil)
	deadline := time.Now().Add(20 * time.Second)
	for completed.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the stalled backfill pHash was not retried to completion (ended %t)", runner.ended.Load())
		}
		// A pass that meets the asset between its failure and the job's
		// retry reports a conflict; the recovery loop logs it and moves on.
		if err := service.scheduleMissingMediaFingerprints(ctx); err != nil {
			t.Logf("schedule pass: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if got := runner.runs[runner.stalledAsset]; len(got) != 2 || !runner.ended.Load() {
		t.Fatalf("backfill runs = %v, want the ended run and one immediate retry", got)
	}
}
