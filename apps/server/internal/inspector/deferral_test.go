package inspector

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// fakeProbe is an FFprobe stand-in running body.
func fakeProbe(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// inspectOnce runs one inspection on a worker and reports what became of it.
func inspectOnce(t *testing.T, config Config, work storage.InspectionWork) *stallRepository {
	t.Helper()
	repository := &stallRepository{works: []storage.InspectionWork{work}}
	config.Concurrency, config.PollInterval = 1, 10*time.Millisecond
	service := New(repository, config)
	t.Cleanup(func() { _ = service.Close() })
	service.Notify()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		repository.mutex.Lock()
		done := len(repository.completed) + len(repository.failed) + len(repository.deferred)
		repository.mutex.Unlock()
		if done == 1 {
			break
		}
	}
	return repository
}

func probeOnce(t *testing.T, config Config, work storage.InspectionWork) error {
	t.Helper()
	service := New(&stallRepository{}, Config{Path: config.Path, Timeout: config.Timeout, Concurrency: 1,
		PollInterval: time.Hour})
	t.Cleanup(func() { _ = service.Close() })
	_, err := service.ProbeNominalFrameRate(context.Background(), work)
	return err
}

// A replica on a stalled mount followed by one that
// fails defers the file; the later failure does not erase the deferral.
func TestAStalledReplicaIsNotErasedByALaterFailure(t *testing.T) {
	installDeadMount(t)
	// The mount is stalled: a lookup on it outlived its caller.
	if _, err := lookupWithin("/dead/library", 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first lookup = %v", err)
	}
	work := storage.InspectionWork{BlobID: "mixed", Locations: []storage.InspectionLocation{
		{SourceRoot: "/dead/library", RelativePath: "a.mp4"},
		{SourceRoot: t.TempDir(), RelativePath: "missing.mp4"},
	}}
	config := Config{Path: fakeProbe(t, "exit 1"), Timeout: time.Second}
	var deferred ProbeDeferredError
	if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
		t.Fatalf("probe with a stalled and a failing replica = %v; want a deferral", err)
	}
	repository := inspectOnce(t, config, work)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.deferred) != 1 || len(repository.failed) != 0 {
		t.Fatalf("deferred %v, failed %v; want the file deferred, no attempt spent", repository.deferred,
			repository.failed)
	}
}

// stallMediaReads makes the mount check's read of a media file block, as on a
// dead mount, until the test ends.
func stallMediaReads(t *testing.T) {
	t.Helper()
	resetMediaPathResolverForTest(t)
	block := make(chan struct{})
	previousSample, previousTimeout := sampleMediaFile, mountCheckTimeout
	sampleMediaFile = func(string) error {
		<-block
		return errors.New("input/output error")
	}
	mountCheckTimeout = 100 * time.Millisecond
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(block) })
		sampleMediaFile, mountCheckTimeout = previousSample, previousTimeout
		resetMediaPathResolverForTest(t)
	})
}

func mediaDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "video.mp4"), []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	return directory
}

// FFprobe hitting its deadline on a file whose
// path resolved, while its mount does not answer a read, is the mount: the
// probe defers and the inspection keeps its attempts.
func TestAProbeStalledOnItsMountAfterThePathResolvedIsDeferred(t *testing.T) {
	stallMediaReads(t)
	config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 300 * time.Millisecond}
	var deferred ProbeDeferredError
	work := storage.InspectionWork{BlobID: "stalled", Locations: []storage.InspectionLocation{
		{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
	if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
		t.Fatalf("probe stalled on its mount = %v; want a deferral", err)
	}
	work = storage.InspectionWork{BlobID: "stalled", Locations: []storage.InspectionLocation{
		{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
	repository := inspectOnce(t, config, work)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.deferred) != 1 || len(repository.failed) != 0 {
		t.Fatalf("deferred %v, failed %v; want the file deferred", repository.deferred, repository.failed)
	}
}

// FFprobe timing out on a file its mount reads
// back at once is the file: it fails and spends an attempt, so a broken file
// is never deferred forever.
func TestAProbeTimingOutOnAHealthyMountIsAFailure(t *testing.T) {
	resetMediaPathResolverForTest(t)
	config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 300 * time.Millisecond}
	work := storage.InspectionWork{BlobID: "slow", Locations: []storage.InspectionLocation{
		{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
	var deferred ProbeDeferredError
	if err := probeOnce(t, config, work); err == nil || errors.As(err, &deferred) ||
		!strings.Contains(err.Error(), "timeout") {
		t.Fatalf("probe timing out on a healthy mount = %v; want a timeout failure", err)
	}
	repository := inspectOnce(t, config, work)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.failed) != 1 || len(repository.deferred) != 0 {
		t.Fatalf("failed %v, deferred %v; want the file failed", repository.failed, repository.deferred)
	}
}

// FFprobe missing at a later replica does not
// erase an earlier replica's stalled mount: the file is deferred, counted.
func TestAStalledReplicaIsNotErasedByMissingFFprobe(t *testing.T) {
	installDeadMount(t)
	if _, err := lookupWithin("/dead/library", 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first lookup = %v", err)
	}
	work := storage.InspectionWork{BlobID: "mixed", Locations: []storage.InspectionLocation{
		{SourceRoot: "/dead/library", RelativePath: "a.mp4"},
		{SourceRoot: t.TempDir(), RelativePath: "b.mp4"},
	}}
	config := Config{Path: filepath.Join(t.TempDir(), "no-ffprobe"), Timeout: time.Second}
	var deferred ProbeDeferredError
	if err := probeOnce(t, config, work); !errors.As(err, &deferred) || deferred.Code != "mount_stalled" {
		t.Fatalf("probe with a stalled replica and FFprobe missing = %v; want a mount_stalled deferral", err)
	}
	repository := inspectOnce(t, config, work)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.failed) != 0 || len(repository.deferrals) != 1 || repository.deferrals[0].Code != "mount_stalled" ||
		!repository.deferrals[0].Counted {
		t.Fatalf("failed %v, deferrals %+v; want one counted mount_stalled deferral", repository.failed,
			repository.deferrals)
	}
}

// FFprobe missing is the server's condition, not
// the file's: the file is deferred without counting, never failed.
func TestMissingFFprobeDefersWithoutCounting(t *testing.T) {
	resetMediaPathResolverForTest(t)
	work := storage.InspectionWork{BlobID: "any", Locations: []storage.InspectionLocation{
		{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
	config := Config{Path: filepath.Join(t.TempDir(), "no-ffprobe"), Timeout: time.Second}
	var deferred ProbeDeferredError
	if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
		t.Fatalf("probe without FFprobe = %v; want a deferral", err)
	}
	repository := inspectOnce(t, config, work)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.failed) != 0 || len(repository.deferrals) != 1 ||
		repository.deferrals[0].Code != "ffprobe_unavailable" || repository.deferrals[0].Counted {
		t.Fatalf("failed %v, deferrals %+v; want one uncounted ffprobe_unavailable deferral", repository.failed,
			repository.deferrals)
	}
}

// failMediaReads makes the mount check's read fail at once with err.
func failMediaReads(t *testing.T, err error) {
	t.Helper()
	resetMediaPathResolverForTest(t)
	previous := sampleMediaFile
	sampleMediaFile = func(string) error { return err }
	t.Cleanup(func() {
		sampleMediaFile = previous
		resetMediaPathResolverForTest(t)
	})
}

// Consecutive deferrals back off, 3 minutes
// doubling to at most 6 hours.
func TestConsecutiveDeferralsBackOff(t *testing.T) {
	failMediaReads(t, &os.PathError{Op: "read", Path: "video.mp4", Err: syscall.EIO})
	now := time.Now()
	mediaPathResolver.mutex.Lock()
	mediaPathResolver.now = func() time.Time { return now }
	mediaPathResolver.mutex.Unlock()
	config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 200 * time.Millisecond}
	for deferrals, want := range map[int]time.Duration{0: 3 * time.Minute, 1: 6 * time.Minute,
		2: 12 * time.Minute, 6: 192 * time.Minute, 7: 6 * time.Hour, 9: 6 * time.Hour} {
		resetMediaPathResolverForTest(t) // a temporary directory's mount may be shared: start it fresh
		mediaPathResolver.mutex.Lock()
		mediaPathResolver.now = func() time.Time { return now }
		mediaPathResolver.mutex.Unlock()
		work := storage.InspectionWork{BlobID: "slow", Deferrals: deferrals, Locations: []storage.InspectionLocation{
			{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
		repository := inspectOnce(t, config, work)
		repository.mutex.Lock()
		seen := append([]storage.InspectionDeferral(nil), repository.deferrals...)
		repository.mutex.Unlock()
		if len(seen) != 1 || !seen[0].Counted || seen[0].Until.Sub(now) != want {
			t.Fatalf("after %d deferrals: %+v; want one counted, waiting %s", deferrals, seen, want)
		}
	}
}

// After maxConsecutiveDeferrals in a row, FFprobe
// timing out is the file's again: it spends an attempt.
func TestAfterTenDeferralsAProbeTimeoutSpendsAnAttempt(t *testing.T) {
	failMediaReads(t, &os.PathError{Op: "read", Path: "video.mp4", Err: syscall.EIO})
	config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 200 * time.Millisecond}
	for deferrals, wantFailed := range map[int]bool{maxConsecutiveDeferrals - 1: false, maxConsecutiveDeferrals: true} {
		resetMediaPathResolverForTest(t)
		work := storage.InspectionWork{BlobID: "slow", Deferrals: deferrals,
			Locations: []storage.InspectionLocation{{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
		repository := inspectOnce(t, config, work)
		repository.mutex.Lock()
		failed, deferred := len(repository.failed), len(repository.deferred)
		repository.mutex.Unlock()
		if wantFailed && (failed != 1 || deferred != 0) {
			t.Fatalf("after %d deferrals: failed %d, deferred %d; want the timeout counted as the file's",
				deferrals, failed, deferred)
		}
		if !wantFailed && (failed != 0 || deferred != 1) {
			t.Fatalf("after %d deferrals: failed %d, deferred %d; want it deferred", deferrals, failed, deferred)
		}
	}
}

// A tail read failing the way a network mount
// fails (timed out, I/O error, stale handle) is the mount not answering.
func TestATailReadFailingLikeANetworkMountDefers(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ETIMEDOUT, syscall.EIO, syscall.ESTALE} {
		t.Run(errno.Error(), func(t *testing.T) {
			failMediaReads(t, &os.PathError{Op: "read", Path: "video.mp4", Err: errno})
			config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 200 * time.Millisecond}
			work := storage.InspectionWork{BlobID: "slow", Locations: []storage.InspectionLocation{
				{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
			var deferred ProbeDeferredError
			if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
				t.Fatalf("probe whose tail read failed with %v = %v; want a deferral", errno, err)
			}
		})
	}
}

// A probe interrupted by shutdown spends nothing:
// it is deferred, and a mount check it was in says nothing about the file.
func TestAnInterruptedProbeSpendsNothing(t *testing.T) {
	resetMediaPathResolverForTest(t)
	service := New(&stallRepository{}, Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 5 * time.Second,
		Concurrency: 1, PollInterval: time.Hour})
	t.Cleanup(func() { _ = service.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	work := storage.InspectionWork{BlobID: "interrupted", Locations: []storage.InspectionLocation{
		{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
	var deferred ProbeDeferredError
	if _, err := service.ProbeNominalFrameRate(ctx, work); !errors.As(err, &deferred) {
		t.Fatalf("probe interrupted by shutdown = %v; want a deferral", err)
	}

	previous := sampleMediaFile
	sampleMediaFile = func(string) error { time.Sleep(50 * time.Millisecond); return nil }
	t.Cleanup(func() { sampleMediaFile = previous })
	closing := New(&stallRepository{}, Config{Path: "ffprobe", Timeout: time.Second, Concurrency: 1,
		PollInterval: time.Hour})
	_ = closing.Close()
	if closing.mountAnswers(mediaDirectory(t), "video.mp4") {
		t.Fatal("a mount check cut short by shutdown counted as the mount answering")
	}
}

// A graceful shutdown in the middle of an
// inspection gives the claim's attempt back, every time.
func TestAGracefulShutdownMidInspectionGivesTheAttemptBack(t *testing.T) {
	resetMediaPathResolverForTest(t)
	// Deferrals come due at once, so each restart claims the file again.
	mediaPathResolver.mutex.Lock()
	mediaPathResolver.now = func() time.Time { return time.Now().Add(-time.Hour) }
	mediaPathResolver.mutex.Unlock()
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Shutdown"})
	if err != nil {
		t.Fatal(err)
	}
	dir := mediaDirectory(t)
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "video.mp4", SHA256: strings.Repeat("c", 64), Size: 18, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	row := func() (string, int) {
		var status string
		var attempts int
		if err := raw.QueryRowContext(ctx, `SELECT status, attempt_count FROM media_inspections`).Scan(&status,
			&attempts); err != nil {
			t.Fatal(err)
		}
		return status, attempts
	}
	probe := fakeProbe(t, "exec sleep 30")
	for restart := range 3 {
		service := New(database, Config{Path: probe, Timeout: time.Minute, Concurrency: 1,
			PollInterval: 10 * time.Millisecond})
		service.Notify()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if status, _ := row(); status == string(storage.InspectionRunning) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("restart %d never claimed the file", restart)
			}
		}
		time.Sleep(50 * time.Millisecond) // FFprobe is running
		_ = service.Close()
		// Recorded by the shutdown itself, before any restart resets anything.
		if status, attempts := row(); status != string(storage.InspectionPending) || attempts != 0 {
			t.Fatalf("after shutdown %d: %s with %d attempts; want pending with none spent", restart, status, attempts)
		}
		if err := database.ResetInterruptedInspections(ctx); err != nil {
			t.Fatal(err)
		}
		if status, attempts := row(); status != string(storage.InspectionPending) || attempts != 0 {
			t.Fatalf("after restart %d: %s with %d attempts; want pending with none spent", restart, status, attempts)
		}
	}
}

// FFprobe is looked up on every readiness check,
// so one removed after startup is reported.
func TestRemovingFFprobeAfterStartIsReported(t *testing.T) {
	path := fakeProbe(t, "exit 0")
	service := New(&stallRepository{}, Config{Path: path, Concurrency: 1, Timeout: time.Second,
		PollInterval: time.Hour})
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Ready(context.Background()); err != nil || !service.Capabilities().Available {
		t.Fatalf("ready with FFprobe present = %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := service.Ready(context.Background()); err == nil || service.Capabilities().Available {
		t.Fatal("FFprobe removed after startup was still reported available")
	}
}

// While FFprobe is missing the workers claim one
// file per round and hold the rest, the rounds backing off 3 minutes
// doubling, and the service reports the work it holds back.
func TestMissingFFprobeBacksOffAndHoldsClaims(t *testing.T) {
	resetMediaPathResolverForTest(t)
	var mutex sync.Mutex
	now := time.Now()
	mediaPathResolver.mutex.Lock()
	mediaPathResolver.now = func() time.Time {
		mutex.Lock()
		defer mutex.Unlock()
		return now
	}
	mediaPathResolver.mutex.Unlock()
	advance := func(by time.Duration) time.Time {
		mutex.Lock()
		defer mutex.Unlock()
		now = now.Add(by)
		return now
	}
	dir := mediaDirectory(t)
	var works []storage.InspectionWork
	for _, blob := range []string{"one", "two", "three"} {
		works = append(works, storage.InspectionWork{BlobID: blob, Locations: []storage.InspectionLocation{
			{SourceRoot: dir, RelativePath: "video.mp4"}}})
	}
	repository := &stallRepository{works: works}
	service := New(repository, Config{Path: filepath.Join(t.TempDir(), "no-ffprobe"), Concurrency: 1,
		Timeout: time.Second, PollInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = service.Close() })
	deferrals := func() []storage.InspectionDeferral {
		repository.mutex.Lock()
		defer repository.mutex.Unlock()
		return append([]storage.InspectionDeferral(nil), repository.deferrals...)
	}
	start := advance(0)
	service.Notify()
	for round, wait := range []time.Duration{3 * time.Minute, 6 * time.Minute, 12 * time.Minute} {
		for deadline := time.Now().Add(3 * time.Second); len(deferrals()) <= round; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("round %d claimed nothing", round)
			}
		}
		time.Sleep(100 * time.Millisecond) // the other files stay unclaimed
		seen := deferrals()
		if len(seen) != round+1 || seen[round].Counted || seen[round].Until.Sub(start) != wait {
			t.Fatalf("round %d: deferrals %+v; want one more, uncounted, waiting %s", round, seen, wait)
		}
		if !service.WaitingForFFprobe(context.Background()) {
			t.Fatal("the service did not report inspections held back for FFprobe")
		}
		start = advance(wait + time.Second)
	}
}
