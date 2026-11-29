package generatedassets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// failFastSeekAt is a fakeFrameFFmpeg rule failing the fast seek of the
// sample at seconds, so Stash's accurate-seek fallback starts there.
func failFastSeekAt(seconds float64) string {
	return "if [ \"$seek\" = " + fmt.Sprint(seconds) + " ] && [ -n \"$fast\" ]; then echo boom >&2; exit 1; fi\n"
}

// slowAccurateSeek is a fakeFrameFFmpeg rule for accurate-seek grabs that
// decode from the start of a long file: they log a damage line, as a
// damaged file would, and run far past any test budget. exec makes the kill
// reach the sleeping process at once.
const slowAccurateSeek = "if [ -z \"$fast\" ]; then echo '[hevc @ 0x1] Invalid NAL unit size (0 > 9).' >&2; exec sleep 30; fi\n"

func requireDeferred(t *testing.T, what string, err error, frame int, seconds float64) {
	t.Helper()
	if !errors.Is(err, errFingerprintDeferred) || errors.Is(err, errMediaDamaged) ||
		errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%s = %v, want the pHash deferred, neither damage nor a timeout", what, err)
	}
	if want := fmt.Sprintf("frame %d at %s failed its fast seek", frame, formatSeconds(seconds)); !strings.Contains(err.Error(), want) {
		t.Fatalf("%s = %v, want it to name the sample that started the fallback (%q)", what, err, want)
	}
	if code, retryable := classifyGenerationFailure(err); code != storage.FingerprintDeferredSlowSeek || retryable {
		t.Fatalf("%s = %s/%t, want %s, not retried as a job", what, code, retryable, storage.FingerprintDeferredSlowSeek)
	}
}

// TestSlowSeekFallbackWithinItsBudgetKeepsEveryFrame grabs the frames of a
// source whose fast seek fails at frame 6, where the accurate seeks return
// other pixels, with and without a fallback budget: a fallback that
// finishes in time gives exactly the frames, hence the pHash, it gave
// before, on a flat source and on a VR one with the thread-variance check.
func TestSlowSeekFallbackWithinItsBudgetKeepsEveryFrame(t *testing.T) {
	times := stashPHashFrameTimes(10)
	ffmpeg, log := fakeFrameFFmpeg(t, failFastSeekAt(times[6])+
		"if [ -z \"$fast\" ]; then cat \"$(dirname \"$0\")/other.bmp\"; exit 0; fi\n")
	for _, source := range []stashPHashSource{
		{duration: 10, layout: videoLayout{codec: "h264", width: 1920, height: 1080}},
		{duration: 10, layout: videoLayout{codec: "hevc", width: 5760, height: 2880}},
	} {
		unbounded, err := (ffmpegGenerator{path: ffmpeg}).sampleStashVideoPHash(context.Background(), "scene.mp4", source)
		if err != nil {
			t.Fatalf("%dx%d without a budget: %v", source.layout.width, source.layout.height, err)
		}
		bounded, err := (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(time.Minute)}).
			sampleStashVideoPHash(context.Background(), "scene.mp4", source)
		if err != nil || bounded != unbounded {
			t.Fatalf("%dx%d within its budget = %016x, %v; want %016x as without one", source.layout.width,
				source.layout.height, bounded, err, unbounded)
		}
	}
	if calls := fakeCalls(t, log); !strings.Contains(strings.Join(calls, "\n"), fmt.Sprint(times[24])+" fast= threads=1") {
		t.Fatalf("the VR check did not decode the accurate-seek samples with one thread: %q", calls)
	}
	// Through generateFingerprint, the stored document is the same too.
	documents := map[time.Duration]string{}
	for _, budget := range []time.Duration{0, time.Hour} {
		output := filepath.Join(t.TempDir(), "phash.json")
		flat := &stashPHashSource{duration: 10, layout: videoLayout{codec: "h264", width: 1920, height: 1080}}
		if err := (ffmpegGenerator{path: ffmpeg}).generateFingerprint(context.Background(), "scene.mp4", output,
			GenerateThumbnailParams{DurationMS: 10_000, stashSource: flat, slowSeekBudget: budget}); err != nil {
			t.Fatalf("budget %s: %v", budget, err)
		}
		payload, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		documents[budget] = string(payload)
	}
	if documents[0] != documents[time.Hour] {
		t.Fatalf("documents differ by budget: %q vs %q", documents[0], documents[time.Hour])
	}
}

// TestSlowSeekFallbackPastItsBudgetDefersThePHash lets the accurate-seek
// grabs run past the budget: they are killed, and the pHash is deferred,
// naming frame 6, whose fast seek failed. The damage line the killed grabs
// logged counts for nothing.
func TestSlowSeekFallbackPastItsBudgetDefersThePHash(t *testing.T) {
	times := stashPHashFrameTimes(10)
	ffmpeg, _ := fakeFrameFFmpeg(t, failFastSeekAt(times[6])+slowAccurateSeek)
	started := time.Now()
	_, err := (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(300 * time.Millisecond)}).
		stashPHashFrames(context.Background(), "scene.mp4", times)
	requireDeferred(t, "fallback past its budget", err, 6, times[6])
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the deferral took %s; the grabs were not killed at the budget", elapsed)
	}

	// Through generateFingerprint with the job's settings: nothing is written.
	output := filepath.Join(t.TempDir(), "phash.json")
	flat := &stashPHashSource{duration: 10, layout: videoLayout{codec: "h264", width: 1920, height: 1080}}
	err = (ffmpegGenerator{path: ffmpeg}).generateFingerprint(context.Background(), "scene.mp4", output,
		GenerateThumbnailParams{DurationMS: 10_000, stashSource: flat, slowSeekBudget: 300 * time.Millisecond})
	requireDeferred(t, "generateFingerprint past its budget", err, 6, times[6])
	if _, statErr := os.Stat(output); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a deferred pHash wrote its output: %v", statErr)
	}
}

// TestSlowSeekFallbackBoundsTheThreadVarianceCheck shares one budget
// between the default-thread accurate seeks of a VR source and the check's
// one-thread accurate seeks. With a 3 s budget and the fallback starting at
// frame 22, the default-thread pass takes about 2 s (three 1 s grabs, two at
// a time) and the one-thread pass about 1.5 s (three 1.5 s grabs at once):
// each fits a fresh budget, but the one-thread pass does not fit what the
// first pass left, so the pHash is deferred during the check.
func TestSlowSeekFallbackBoundsTheThreadVarianceCheck(t *testing.T) {
	previous := threadVarianceConcurrency
	threadVarianceConcurrency = 3
	t.Cleanup(func() { threadVarianceConcurrency = previous })
	times := stashPHashFrameTimes(10)
	ffmpeg, log := fakeFrameFFmpeg(t, failFastSeekAt(times[22])+
		"if [ -z \"$fast\" ] && [ \"$threads\" = 1 ]; then sleep 1.5; fi\n"+
		"if [ -z \"$fast\" ] && [ -z \"$threads\" ]; then sleep 1; fi\n")
	vr := stashPHashSource{duration: 10, layout: videoLayout{codec: "hevc", width: 5760, height: 2880}}
	const budget = 3 * time.Second

	// Each pass on its own fits the budget: without the check's sharing, the
	// one-thread pass would finish and the pHash would be stored.
	frames, err := (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(budget)}).
		stashPHashFrames(context.Background(), "scene.mp4", times)
	if err != nil {
		t.Fatalf("default-thread fallback within a fresh budget: %v", err)
	}
	started := time.Now()
	if err := (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(budget)}).
		checkThreadVariance(context.Background(), "scene.mp4", times, frames); err != nil {
		t.Fatalf("one-thread check within a fresh budget: %v", err)
	}
	if elapsed := time.Since(started); elapsed >= budget-500*time.Millisecond {
		t.Skipf("the one-thread check alone took %s on this host, too close to the %s budget to tell", elapsed, budget)
	}

	// Within one pHash they share it.
	_, err = (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(budget)}).
		sampleStashVideoPHash(context.Background(), "scene.mp4", vr)
	requireDeferred(t, "thread-variance check past the shared budget", err, 22, times[22])
	calls := fakeCalls(t, log)
	if !slices.ContainsFunc(calls, func(call string) bool { return strings.HasSuffix(call, " fast= threads=1") }) {
		t.Fatalf("calls = %q, want the one-thread check started", calls)
	}
}

// TestSlowSeekFallbackEndsBeforeTheEnclosingDeadline gives the fallback a
// budget that outlasts the job: it ends slowSeekDeadlineMargin before the
// job's deadline, so the pHash is deferred while the job can still record
// it, rather than ending as generation_timeout.
func TestSlowSeekFallbackEndsBeforeTheEnclosingDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const available = 2 * time.Minute
		ctx, cancel := context.WithTimeout(t.Context(), available+slowSeekDeadlineMargin)
		defer cancel()
		const frame = 6
		seconds := stashPHashFrameTimes(10)[frame]
		generator := ffmpegGenerator{fallback: newSlowSeekFallback(time.Hour)}
		started := time.Now()
		pass, stop := generator.slowSeekContext(ctx, frame, seconds)
		defer stop()
		<-pass.Done()

		if elapsed := time.Since(started); elapsed != available {
			t.Fatalf("the fallback ended after %s, want %s", elapsed, available)
		}
		if ctx.Err() != nil {
			t.Fatalf("the deferral came after the job's deadline: %v", ctx.Err())
		}
		err := generator.fallback.exhausted(ctx, pass)
		requireDeferred(t, "fallback reaching the job's deadline", err, frame, seconds)
		if !strings.Contains(err.Error(), "past its 2m0s budget") {
			t.Fatalf("error = %v, want the real remaining time", err)
		}
	})
}

// TestFallbackWithTooLittleTimeLeftIsAnOrdinaryTimeout starts the fallback
// 20 s before the job's deadline, leaving it 5 s of a 10 minute budget, less
// than its one-minute minimum share: it never runs, and the attempt ends at
// once as an ordinary, retryable fingerprint_fallback_starved stating the
// time that was left, not deferred onto the long backoff by itself.
func TestFallbackWithTooLittleTimeLeftIsAnOrdinaryTimeout(t *testing.T) {
	times := stashPHashFrameTimes(10)
	ffmpeg, log := fakeFrameFFmpeg(t, failFastSeekAt(times[6])+slowAccurateSeek)
	ctx, cancel := context.WithTimeout(context.Background(), slowSeekDeadlineMargin+5*time.Second)
	defer cancel()
	started := time.Now()
	_, err := (ffmpegGenerator{path: ffmpeg, fallback: newSlowSeekFallback(10 * time.Minute)}).
		stashPHashFrames(ctx, "scene.mp4", times)
	if errors.Is(err, errFingerprintDeferred) || !errors.Is(err, errFallbackStarved) || errors.Is(err, errMediaDamaged) ||
		ctx.Err() != nil {
		t.Fatalf("error = %v (job %v), want a starved fallback while the job is still live", err, ctx.Err())
	}
	if code, retryable := classifyGenerationFailure(err); code != storage.FingerprintFallbackStarved || !retryable {
		t.Fatalf("starved fallback = %s/%t, want a retryable %s", code, retryable, storage.FingerprintFallbackStarved)
	}
	if !strings.Contains(err.Error(), "frame 6 at "+formatSeconds(times[6])) ||
		!(strings.Contains(err.Error(), "only 19.") || strings.Contains(err.Error(), "only 20s")) ||
		!strings.Contains(err.Error(), "of the job's time left") {
		t.Fatalf("error = %v, want the sample and the ~20s that was left", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the starved fallback took %s; it should not run", elapsed)
	}
	if calls := fakeCalls(t, log); slices.ContainsFunc(calls, func(call string) bool { return strings.Contains(call, " fast= ") }) {
		t.Fatalf("a starved fallback ran accurate seeks: %q", calls)
	}
}

// TestRepeatedlyStarvedFallbackIsDeferred runs the same pHash job attempt
// after attempt on a source whose fast-seek pass always leaves the fallback
// less than its minimum share (a 20 s fingerprint budget). The first
// attempts end as the retryable fingerprint_fallback_starved; the
// fallbackStarvationLimit-th in a row is deferred onto the long ladder
// instead, so recovery does not retry it on the short ladder forever.
func TestRepeatedlyStarvedFallbackIsDeferred(t *testing.T) {
	times := stashPHashFrameTimes(10)
	ffmpeg, _ := fakeFrameFFmpeg(t, failFastSeekAt(times[6])+slowAccurateSeek)
	probe := fakeProbe(t, `{"format":{"duration":"10"},"streams":[{"codec_type":"video","codec_name":"h264",`+
		`"width":1920,"height":1080,"disposition":{"default":1}}]}`)
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", Type: "perceptual_fingerprint",
			GeneratorVersion: perceptualFingerprintVersion, Parameters: []byte(`{"durationMS":10000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: mediaSHA256,
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
		FFprobePath: probe, FingerprintTimeout: 20 * time.Second}, ffmpegGenerator{path: ffmpeg})
	for attempt := 1; attempt <= fallbackStarvationLimit+1; attempt++ {
		_, err := service.Run(context.Background(), "fingerprint-asset", "job-1")
		var runErr *RunError
		if !errors.As(err, &runErr) {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if attempt < fallbackStarvationLimit {
			if runErr.Code != storage.FingerprintFallbackStarved || !IsRetryable(err) {
				t.Fatalf("attempt %d = %s (retryable %t), want a retryable %s", attempt, runErr.Code, IsRetryable(err),
					storage.FingerprintFallbackStarved)
			}
			continue
		}
		if attempt == fallbackStarvationLimit {
			if runErr.Code != storage.FingerprintDeferredSlowSeek || IsRetryable(err) ||
				!strings.Contains(repository.failedAssetMessage, fmt.Sprintf("starved %d attempts in a row", attempt)) {
				t.Fatalf("attempt %d = %s (retryable %t, message %q), want it deferred onto the long ladder", attempt,
					runErr.Code, IsRetryable(err), repository.failedAssetMessage)
			}
			continue
		}
		// The deferral ends the run of starved attempts: the next attempt,
		// after the long wait, starts counting again.
		if runErr.Code != storage.FingerprintFallbackStarved {
			t.Fatalf("attempt %d after the deferral = %s, want the count to start again", attempt, runErr.Code)
		}
	}
}

// TestHardwarePassHasNoFallbackBudget keeps a GPU pass's accurate seeks on
// the job's deadline, which the breaker judges, and never starts the
// fallback's budget for them.
func TestHardwarePassHasNoFallbackBudget(t *testing.T) {
	fallback := newSlowSeekFallback(time.Millisecond)
	ctx, cancel := (ffmpegGenerator{hwaccel: "vaapi", fallback: fallback}).slowSeekContext(context.Background(), 3, 1)
	defer cancel()
	if _, ok := ctx.Deadline(); ok || !fallback.started.IsZero() {
		t.Fatalf("a hardware accurate-seek pass got a fallback deadline (started %v)", fallback.started)
	}
	if newSlowSeekFallback(0).budget != 10*time.Minute {
		t.Fatalf("default fallback budget = %s, want 10m", newSlowSeekFallback(0).budget)
	}
}

// TestClassificationOrderIsUnchangedByTheDeferral keeps the order the
// failure codes were judged in: the deadline first, then a GPU stall, and
// damage only after both. The deferral sits after the stall and before
// damage, so neither a timeout nor a stall is ever reported as deferred and
// a deferral is never reported as damage.
func TestClassificationOrderIsUnchangedByTheDeferral(t *testing.T) {
	for _, item := range []struct {
		err  error
		code string
	}{
		{errors.Join(context.DeadlineExceeded, errHardwareDecodeStalled, errFingerprintDeferred, errMediaDamaged), "generation_timeout"},
		{errors.Join(errHardwareDecodeStalled, errFingerprintDeferred, errMediaDamaged), "hardware_decode_stalled"},
		{errors.Join(errFingerprintDeferred, errMediaDamaged), storage.FingerprintDeferredSlowSeek},
		{errors.Join(errHardwareDecodeStalled, errMediaDamaged), "hardware_decode_stalled"},
		{errors.Join(context.DeadlineExceeded, errMediaDamaged), "generation_timeout"},
		{errMediaDamaged, "media_damaged"},
	} {
		if code, _ := classifyGenerationFailure(item.err); code != item.code {
			t.Fatalf("%v = %s, want %s", item.err, code, item.code)
		}
	}
}

// TestServiceDefersAPHashWhoseFallbackRunsPastItsBudget runs a VR pHash job
// whose accurate-seek fallback outlasts Config.FingerprintSlowSeekBudget:
// the job fails as fingerprint_deferred_slow_seek, not retryable as a job
// (the repair pass retries it after its long backoff), stores nothing, and
// its message names the sample that started the fallback.
func TestServiceDefersAPHashWhoseFallbackRunsPastItsBudget(t *testing.T) {
	times := stashPHashFrameTimes(10)
	ffmpeg, _ := fakeFrameFFmpeg(t, failFastSeekAt(times[6])+slowAccurateSeek)
	probe := fakeProbe(t, `{"format":{"duration":"10"},"streams":[{"codec_type":"video","codec_name":"hevc",`+
		`"width":5760,"height":2880,"disposition":{"default":1}}]}`)
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", Type: "perceptual_fingerprint",
			GeneratorVersion: perceptualFingerprintVersion, Parameters: []byte(`{"durationMS":10000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: mediaSHA256,
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
		FFprobePath: probe, FingerprintSlowSeekBudget: 300 * time.Millisecond}, ffmpegGenerator{path: ffmpeg})
	_, err := service.Run(context.Background(), "fingerprint-asset", "job-1")
	var runErr *RunError
	if !errors.As(err, &runErr) || runErr.Code != storage.FingerprintDeferredSlowSeek || IsRetryable(err) ||
		runErr.SoftwareRetry {
		t.Fatalf("Run = %v, want a %s failure that is not retried as a job", err, storage.FingerprintDeferredSlowSeek)
	}
	requireDeferred(t, "Run", runErr.Cause, 6, times[6])
	if repository.completed || len(repository.fingerprints) != 0 ||
		repository.failedAssetCode != storage.FingerprintDeferredSlowSeek ||
		repository.failedAttemptCode != storage.FingerprintDeferredSlowSeek || len(repository.executors) != 1 {
		t.Fatalf("repository = %#v, want one attempt failed as deferred and nothing stored", repository)
	}
	if want := "frame 6 at " + formatSeconds(times[6]); !strings.Contains(repository.failedAssetMessage, want) {
		t.Fatalf("asset message %q does not name the sample that started the fallback (%q)",
			repository.failedAssetMessage, want)
	}
	if storage.FingerprintFailureRepairable(repository.failedAssetCode) == false {
		t.Fatal("a deferred pHash is never repaired")
	}
}
