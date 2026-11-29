package generatedassets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disintegration/imaging"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// logArgsRule logs every invocation's arguments to args.log.
const logArgsRule = "echo \"$*\" >> \"$(dirname \"$0\")/args.log\"\n"

// hardwareStallRule makes the fake FFmpeg hang on every hardware decode, as
// a wedged i915 does, after printing a damage line the killed decoder must
// not be blamed for. The hang is a child of the shell, so the child keeps the
// output pipes open after the shell is killed, and only WaitDelay lets the
// grab return; until then the decode counts as still running.
const hardwareStallRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) echo '[hevc @ 0x1] Invalid NAL unit size (0 > 9).' >&2; sleep 30;; esac\n"

// hardwareExitsOnKillRule hangs every hardware decode in a process that a
// kill ends at once, output and all.
const hardwareExitsOnKillRule = logArgsRule + "case \" $* \" in *\" -hwaccel \"*) exec sleep 30;; esac\n"

// shortKillGrace shortens how long a killed FFmpeg may hold the job.
func shortKillGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	previous := hardwarestall.KillGrace
	hardwarestall.KillGrace = grace
	t.Cleanup(func() { hardwarestall.KillGrace = previous })
}

// captureWarnings sends the default logger's records to a buffer.
func captureWarnings(t *testing.T) *lockedBuffer {
	t.Helper()
	buffer := &lockedBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buffer, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (buffer *lockedBuffer) Write(payload []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buffer.Write(payload)
}

func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.buffer.String()
}

func stalledHardwareGenerator(ffmpeg string, breaker *hardwareDecodeBreaker) ffmpegGenerator {
	return ffmpegGenerator{path: ffmpeg, hwaccel: "vaapi", device: "/dev/dri/renderD128", decode: breaker}
}

// argsLog is every invocation the fake FFmpeg logged with its arguments (see
// fakeCalls for what a killed fake leaves out).
func argsLog(t *testing.T, ffmpeg string) []string {
	t.Helper()
	return fakeCalls(t, filepath.Join(filepath.Dir(ffmpeg), "args.log"))
}

func hardwareCalls(calls []string) int {
	count := 0
	for _, call := range calls {
		if strings.Contains(call, "-hwaccel") {
			count++
		}
	}
	return count
}

// writeWhiteFrame writes hw.bmp beside the fake FFmpeg: a white 160x90
// frame, so a GPU frame differs from the software one in every pixel.
func writeWhiteFrame(t *testing.T, ffmpeg string) {
	t.Helper()
	file, err := os.Create(filepath.Join(filepath.Dir(ffmpeg), "hw.bmp"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := imaging.Encode(file, imaging.New(stashPHashWidth, 90, color.White), imaging.BMP); err != nil {
		t.Fatal(err)
	}
}

// TestOpenBreakerFailsHardwareGrabsWithoutTouchingTheGPU fails a hardware
// grab that would start while the breaker is open.
func TestOpenBreakerFailsHardwareGrabsWithoutTouchingTheGPU(t *testing.T) {
	captureWarnings(t)
	ffmpeg, _ := fakeFrameFFmpeg(t, hardwareStallRule)
	breaker := &hardwareDecodeBreaker{}
	breaker.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	for _, slowSeek := range []bool{false, true} {
		_, err := stalledHardwareGenerator(ffmpeg, breaker).grabStashPHashFrame(context.Background(), "scene.mp4", 1, slowSeek, 0)
		if !errors.Is(err, errHardwareDecodeStalled) {
			t.Fatalf("grab with the breaker open = %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(ffmpeg), "args.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a grab with the breaker open ran FFmpeg")
	}
}

// TestKillIsReportedWhicheverWaitSeesFirst cancels a running FFmpeg and
// waits only once its exit is also visible, so the wait's select may take
// either: the kill must be reported every time.
func TestKillIsReportedWhicheverWaitSeesFirst(t *testing.T) {
	ffmpeg, _ := fakeFrameFFmpeg(t, "exec sleep 30\n")
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		run, err := startKillableCommand(exec.CommandContext(ctx, ffmpeg), nil)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		<-run.Exited()
		if _, killed := run.Wait(ctx); !killed {
			t.Fatal("a process killed by its context's end was reported as exiting by itself")
		}
	}
	// A process that exits by itself before its context ends was not killed.
	ffmpeg, _ = fakeFrameFFmpeg(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	run, err := startKillableCommand(exec.CommandContext(ctx, ffmpeg), nil)
	if err != nil {
		t.Fatal(err)
	}
	<-run.Exited()
	cancel()
	if _, killed := run.Wait(ctx); killed {
		t.Fatal("a process that exited by itself was reported killed")
	}
}

// TestHardwareThumbnailProbeTripsAtItsDeadline gives the planner's hardware
// thumbnail probe the breaker: a probe its deadline kills trips it, and no
// hardware probe runs while it is open.
func TestHardwareThumbnailProbeTripsAtItsDeadline(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	captureWarnings(t)
	ffmpeg, _ := fakeFrameFFmpeg(t, hardwareExitsOnKillRule)
	planner := newFFmpegPlanner(ffmpeg, "ffprobe")
	planner.decode = &hardwareDecodeBreaker{}
	vaapi := hardwareCandidate{backend: "vaapi", hwaccel: "vaapi"}
	device := hardwareDevice{id: "vaapi-abc", argument: "/dev/dri/renderD128"}
	generator, paused := planner.hardwareGenerator(vaapi, device, "thumbnail")
	if paused || generator.decode != planner.decode {
		t.Fatalf("thumbnail probe generator = %#v, paused %t; want it watched", generator, paused)
	}
	if transcode, _ := planner.hardwareGenerator(vaapi, device, "transcode"); transcode.decode != nil {
		t.Fatal("a rendition probe was given the decode breaker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := probeThumbnail(ctx, generator, "scene.mp4", GenerateThumbnailParams{AssetType: "thumbnail",
		Width: 640, Height: 360, TimestampMS: 1000}); err == nil {
		t.Fatal("a wedged probe succeeded")
	}
	if !planner.decode.open("/dev/dri/renderD128") {
		t.Fatal("a hardware probe killed at its deadline did not trip the breaker")
	}
	if _, paused := planner.hardwareGenerator(vaapi, device, "thumbnail"); !paused {
		t.Fatal("a hardware thumbnail probe is planned while hardware decoding is paused")
	}
}

// TestDeadlineOutcomesLeaveDeviceHealthToTheBreaker: a watched hardware
// decode that ends in the job's deadline or a cancellation is not recorded
// as a device failure.
func TestDeadlineOutcomesLeaveDeviceHealthToTheBreaker(t *testing.T) {
	for name, failure := range map[string]error{
		"deadline":     context.DeadlineExceeded,
		"cancellation": fmt.Errorf("decode: %w", context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			mediaRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
				Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
				Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
			}}
			var results []string
			planner := recordingPlanner{results: &results, staticPlanner: staticPlanner{executors: []PlannedExecutor{
				{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg", Generator: generatedAssetGeneratorStub{err: failure}},
				{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg fallback")}},
			}}}
			service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
			if _, err := service.Run(context.Background(), "asset-1", "job-1"); err != nil {
				t.Fatal(err)
			}
			for _, result := range results {
				if strings.HasPrefix(result, "vaapi:") {
					t.Fatalf("executor health results = %v, want none for the device", results)
				}
			}
		})
	}
}

// TestStallTimerOutlivesAShorterJobDeadline runs a hardware grab whose job
// deadline comes before its stall timer. A decode the deadline's kill ends
// says nothing and trips nothing; one still running when the stall timer
// fires trips the breaker even though the job has ended, and is never
// regrabbed or blamed on the source.
func TestStallTimerOutlivesAShorterJobDeadline(t *testing.T) {
	captureWarnings(t)
	// The kill ends this one at the deadline.
	shortKillGrace(t, 200*time.Millisecond)
	ffmpeg, _ := fakeFrameFFmpeg(t, hardwareExitsOnKillRule)
	breaker := &hardwareDecodeBreaker{stallTimeout: 600 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	// A sprite tile is one bounded hardware grab (fingerprints always decode
	// on the CPU).
	tile := GenerateThumbnailParams{Width: 160, Height: 90}
	_, err := stalledHardwareGenerator(ffmpeg, breaker).grabSpriteFrame(ctx, "scene.mp4",
		filepath.Join(t.TempDir(), "tile.jpg"), 1, tile)
	deadline := ctx.Err()
	cancel()
	if err == nil || !errors.Is(deadline, context.DeadlineExceeded) || errors.Is(err, errHardwareDecodeStalled) {
		t.Fatalf("grab past the job deadline = %v (job %v), want the deadline's kill", err, deadline)
	}
	time.Sleep(700 * time.Millisecond)
	if breaker.open("/dev/dri/renderD128") {
		t.Fatal("a decode the deadline's kill ended tripped the breaker")
	}

	// This one keeps running (its output open) past the stall timer. The
	// deadline leaves the fake shell time to start its hang under load; one
	// killed before then would simply exit.
	shortKillGrace(t, 3*time.Second)
	ffmpeg, _ = fakeFrameFFmpeg(t, hardwareStallRule)
	breaker = &hardwareDecodeBreaker{stallTimeout: 1500 * time.Millisecond}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = stalledHardwareGenerator(ffmpeg, breaker).grabSpriteFrame(ctx, "scene.mp4",
		filepath.Join(t.TempDir(), "tile.jpg"), 1, tile)
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, errMediaDamaged) {
		t.Fatalf("stalled grab past the job deadline = %v (job %v), want the deadline", err, ctx.Err())
	}
	if code, _ := classifyGenerationFailure(err); strings.HasPrefix(code, "media_") {
		t.Fatalf("stalled grab past the job deadline was blamed on the media: %s", code)
	}
	if !breaker.open("/dev/dri/renderD128") {
		t.Fatal("a decode still running at the stall timer did not trip the breaker after the job's deadline")
	}
	if calls := argsLog(t, ffmpeg); len(calls) != 1 {
		t.Fatalf("calls = %q, want the hardware grab only: no regrab once the job has ended", calls)
	}
}

// TestHardwareDecodeStallIsNeverContentInvalid holds a stall, whatever the
// killed decoder printed, to a retryable infrastructure failure.
func TestHardwareDecodeStallIsNeverContentInvalid(t *testing.T) {
	stall := fmt.Errorf("extract sprite frame at 10.000s: %w: [hevc @ 0x1] Invalid NAL unit size (0 > 9). "+
		"invalid data found", errHardwareDecodeStalled)
	code, retryable := classifyGenerationFailure(stall)
	if code != "hardware_decode_stalled" || !retryable || contentInvalidCandidate(code) {
		t.Fatalf("stall = %s/%t, want a retryable hardware_decode_stalled", code, retryable)
	}
	if message := storage.GeneratedAssetFailureMessage(code); !strings.Contains(message, "stalled") {
		t.Fatalf("stall failure message = %q", message)
	}
}

// TestStalledHardwareSpriteTileFailsTheAttempt hangs a hardware sprite tile:
// the attempt fails as a stall within the bound, so software redoes it. A
// sprite that starts a tile while the breaker is open stops the same way
// without touching the GPU.
func TestStalledHardwareSpriteTileFailsTheAttempt(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	captureWarnings(t)
	ffmpeg, _ := fakeFrameFFmpeg(t, hardwareStallRule)
	breaker := &hardwareDecodeBreaker{stallTimeout: 300 * time.Millisecond}
	output := filepath.Join(t.TempDir(), "sprite.jpg")
	params := GenerateThumbnailParams{Width: 160, Height: 90, IntervalMS: 10_000, Columns: 2, Rows: 2}
	started := time.Now()
	generator := stalledHardwareGenerator(ffmpeg, breaker)
	generator.source = hwgraph.Source{Codec: "hevc", Width: 7680, Height: 3840}
	err := generator.generateSprite(context.Background(), "scene.mp4", output, params)
	if !errors.Is(err, errHardwareDecodeStalled) || time.Since(started) > 10*time.Second {
		t.Fatalf("stalled sprite = %v after %s, want a stall within the bound", err, time.Since(started))
	}
	if code, _ := classifyGenerationFailure(err); code != "hardware_decode_stalled" {
		t.Fatalf("stalled sprite failure = %s", code)
	}
	if !breaker.open("/dev/dri/renderD128") {
		t.Fatal("a stalled sprite tile did not trip the breaker")
	}
	// The operator is told why: the work, its source and the
	// timeout it went without output for.
	cause := breaker.process().State().Open[0].Cause
	if cause.Source != hardwarestall.SourceGeneratedAssets || cause.Trigger != hardwarestall.TriggerStallTimeout ||
		cause.Operation != hardwarestall.OperationSprite || cause.Timeout != 300*time.Millisecond ||
		cause.Media != (hardwarestall.Media{Codec: "hevc", Width: 7680, Height: 3840}) {
		t.Fatalf("stall cause = %+v", cause)
	}
	ffmpeg, _ = fakeFrameFFmpeg(t, hardwareStallRule)
	err = stalledHardwareGenerator(ffmpeg, breaker).generateSprite(context.Background(), "scene.mp4", output, params)
	if !errors.Is(err, errHardwareDecodeStalled) {
		t.Fatalf("sprite with the breaker open = %v, want the repairable stall", err)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(ffmpeg), "args.log")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("a sprite with the breaker open ran FFmpeg")
	}
}

// TestStalledHardwareThumbnailAndPreviewFailTheAttempt gives thumbnails and
// previews the same stall timer.
func TestStalledHardwareThumbnailAndPreviewFailTheAttempt(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	captureWarnings(t)
	for name, params := range map[string]GenerateThumbnailParams{
		"thumbnail": {AssetType: "thumbnail", Width: 640, Height: 360, TimestampMS: 1000},
		"preview": {AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180, SegmentMS: 1000,
			SegmentStarts: []int64{0, 5000}},
	} {
		t.Run(name, func(t *testing.T) {
			ffmpeg, _ := fakeFrameFFmpeg(t, hardwareStallRule)
			breaker := &hardwareDecodeBreaker{stallTimeout: 300 * time.Millisecond}
			err := stalledHardwareGenerator(ffmpeg, breaker).Generate(context.Background(), "scene.mp4",
				filepath.Join(t.TempDir(), "out"), params)
			if !errors.Is(err, errHardwareDecodeStalled) || !breaker.open("/dev/dri/renderD128") {
				t.Fatalf("stalled %s = %v, breaker open %t", name, err, breaker.open("/dev/dri/renderD128"))
			}
		})
	}
}

// TestRunRedoesAStalledAttemptInSoftwareWithoutBlamingTheDevice leaves the
// device's executor health to the breaker.
func TestRunRedoesAStalledAttemptInSoftwareWithoutBlamingTheDevice(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	var results []string
	planner := recordingPlanner{results: &results, staticPlanner: staticPlanner{executors: []PlannedExecutor{
		{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg",
			Generator: generatedAssetGeneratorStub{err: stalledDecodeError("thumbnail decode", time.Minute)}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg fallback")}},
	}}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
	asset, err := service.Run(context.Background(), "asset-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) ||
		repository.failedAttemptCode != "hardware_decode_stalled" {
		t.Fatalf("stalled attempt = %#v, %#v, %v", asset, repository, err)
	}
	for _, result := range results {
		if strings.HasPrefix(result, "vaapi:") {
			t.Fatalf("executor health results = %v, want none for the stalled device", results)
		}
	}
}

// TestHardwareDecodeBreakerTripsAndResets opens the breaker for its cooldown,
// sends fingerprints, sprites and previews to software meanwhile, and tries
// the GPU again afterwards, warning once each way.
func TestHardwareDecodeBreakerTripsAndResets(t *testing.T) {
	warnings := captureWarnings(t)
	now := time.Date(2026, 11, 11, 3, 0, 0, 0, time.UTC)
	service := &Service{clip: ffmpegGenerator{path: "ffmpeg"}, planner: sensingPlanner{
		capability: Capability{Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128"},
		found:      true,
	}}
	service.hardwareDecode.process().SetClock(func() time.Time { return now })
	firstExecutors := func() []string {
		var names []string
		// Fingerprints always plan software.
		if planDevice(service.fingerprintPlan(context.Background())) != "software" {
			t.Fatal("a fingerprint planned a GPU")
		}
		for _, plan := range []ExecutionPlan{
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite)),
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetPreview))} {
			names = append(names, plan.Executors[0].Name)
		}
		return names
	}
	if got := firstExecutors(); !slices.Equal(got, []string{"vaapi", "vaapi"}) ||
		service.FingerprintHardwareReady(context.Background()) || service.HardwareDecodeStatus() != "" {
		t.Fatalf("before a stall: executors %v, status %q", got, service.HardwareDecodeStatus())
	}
	hardware, _ := service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite)).Executors[0].Generator.(ffmpegGenerator)
	if hardware.decode != &service.hardwareDecode {
		t.Fatal("the hardware sprite generator does not report stalls to the service's breaker")
	}
	watched := service.watchHardwareDecodes([]PlannedExecutor{
		{Name: "qsv", Generator: ffmpegGenerator{path: "ffmpeg", hwaccel: "qsv"}},
		{Name: "software", Generator: ffmpegGenerator{path: "ffmpeg"}},
	})
	if generator := watched[0].Generator.(ffmpegGenerator); generator.decode != &service.hardwareDecode {
		t.Fatal("a planned hardware thumbnail executor does not report stalls to the breaker")
	}
	if generator := watched[1].Generator.(ffmpegGenerator); generator.decode != nil {
		t.Fatal("a software executor was given the breaker")
	}

	service.hardwareDecode.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	now = now.Add(10 * time.Minute)
	// A second stall while open neither warns again nor extends the cooldown.
	service.hardwareDecode.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	if got := firstExecutors(); !slices.Equal(got, []string{"software", "software"}) ||
		service.FingerprintHardwareReady(context.Background()) {
		t.Fatalf("while paused: executors %v", got)
	}
	status := service.HardwareDecodeStatus()
	if !strings.Contains(status, "Hardware decoding paused") || !strings.Contains(status, "2026-11-11T03:00:00Z") ||
		!strings.Contains(status, "until 2026-11-11T03:30:00Z") {
		t.Fatalf("paused status = %q", status)
	}

	now = now.Add(20 * time.Minute)
	if got := firstExecutors(); !slices.Equal(got, []string{"vaapi", "vaapi"}) ||
		service.FingerprintHardwareReady(context.Background()) || service.HardwareDecodeStatus() != "" {
		t.Fatalf("after the cooldown: executors %v, status %q", got, service.HardwareDecodeStatus())
	}
	logged := warnings.String()
	if strings.Count(logged, "hardware decode stalled") != 1 || strings.Count(logged, "hardware decoding resumed") != 1 {
		t.Fatalf("want one trip and one reset warning:\n%s", logged)
	}
}

// TestPausedDeviceSendsOnlyItsOwnThumbnailsToSoftware keys the breaker by
// device: a thumbnail planned on a paused render node never
// starts FFmpeg there and is made in software, while a stall on another
// device leaves this one in use.
func TestPausedDeviceSendsOnlyItsOwnThumbnailsToSoftware(t *testing.T) {
	captureWarnings(t)
	for _, test := range []struct {
		name, stalled string
		gpuUsed       bool
	}{
		{"this device stalled", "/dev/dri/renderD128", false},
		{"another device stalled", "/dev/dri/renderD129", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			mediaRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			ffmpeg, calls := fakeFrameFFmpeg(t, "exit 1\n")
			repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
				Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
				Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
			}}
			planner := staticPlanner{executors: []PlannedExecutor{
				{Name: "vaapi", Generator: ffmpegGenerator{path: ffmpeg, hwaccel: "vaapi", device: "/dev/dri/renderD128"}},
				{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg")}},
			}}
			service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
			service.hardwareDecode.trip(context.Background(), hardwarestall.Stall{Device: test.stalled, Reason: "test"})
			asset, err := service.Run(context.Background(), "asset-1", "job-1")
			if err != nil || asset.Status != string(storage.GeneratedAssetReady) {
				t.Fatalf("thumbnail = %#v, %v", asset, err)
			}
			_, statErr := os.Stat(calls)
			if used := statErr == nil; used != test.gpuUsed {
				t.Fatalf("FFmpeg ran on /dev/dri/renderD128: %t; want %t", used, test.gpuUsed)
			}
		})
	}
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	planner.decode = &hardwareDecodeBreaker{}
	planner.decode.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	vaapi := hardwareCandidate{backend: "vaapi", hwaccel: "vaapi"}
	if _, paused := planner.hardwareGenerator(vaapi, hardwareDevice{id: "a", argument: "/dev/dri/renderD128"}, "thumbnail"); !paused {
		t.Fatal("the stalled device's thumbnail probe is planned")
	}
	if _, paused := planner.hardwareGenerator(vaapi, hardwareDevice{id: "b", argument: "/dev/dri/renderD129"}, "thumbnail"); paused {
		t.Fatal("another device's thumbnail probe was paused")
	}
}

// TestUnkillableFFmpegDoesNotHoldTheJob stands in for a process that does
// not exit even after SIGKILL: the job stops waiting for it and reports the
// job's own deadline, the operator's status lists its pid until it exits,
// and its exit is logged.
func TestUnkillableFFmpegDoesNotHoldTheJob(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	warnings := captureWarnings(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	run := hardwarestall.NewCommand(4242, "ffmpeg")
	started := time.Now()
	err, killed := run.Wait(ctx)
	if !errors.Is(err, errCommandAbandoned) || !errors.Is(err, context.DeadlineExceeded) || !killed ||
		time.Since(started) > 5*time.Second {
		t.Fatalf("unkillable FFmpeg = %v, killed %t, after %s", err, killed, time.Since(started))
	}
	if code, retryable := classifyGenerationFailure(err); code != "generation_timeout" || !retryable {
		t.Fatalf("unkillable FFmpeg = %s/%t, want a retryable generation_timeout", code, retryable)
	}
	breaker := &hardwareDecodeBreaker{}
	if status := breaker.status(); !strings.Contains(status, "Killed FFmpeg still running (pid 4242 since ") ||
		!strings.Contains(status, "only a GPU reset or reboot") {
		t.Fatalf("status with an abandoned FFmpeg = %q", status)
	}
	run.Finish(errors.New("signal: killed"))
	if status := breaker.status(); status != "" {
		t.Fatalf("status after the abandoned FFmpeg exited = %q", status)
	}
	if !strings.Contains(warnings.String(), "killed FFmpeg finally exited") {
		t.Fatalf("the abandoned FFmpeg's exit was not logged:\n%s", warnings)
	}
}

// boundaryPlanner senses a VAAPI device, records executor health, and calls
// onSense while a plan is being built.
type boundaryPlanner struct {
	sensingPlanner
	results *[]string
	onSense func()
}

func (planner boundaryPlanner) SensedPlaybackEncoder(ctx context.Context) (Capability, bool, error) {
	if planner.onSense != nil {
		planner.onSense()
	}
	return planner.sensingPlanner.SensedPlaybackEncoder(ctx)
}

func (planner boundaryPlanner) RecordResult(key string, succeeded bool) {
	*planner.results = append(*planner.results, fmt.Sprintf("%s:%t", key, succeeded))
}

// newBoundaryRun is a GPU-sensing service and a fingerprint asset for a 10 s
// source the probe describes.
func newBoundaryRun(t *testing.T, ffmpeg, probe string, config Config, planner *boundaryPlanner) (*Service,
	*generatedAssetRepositoryStub) {
	t.Helper()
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
	config.PersistentRoot, config.RuntimeRoot, config.FFmpegPath, config.FFprobePath = t.TempDir(), t.TempDir(), ffmpeg, probe
	planner.sensingPlanner = sensingPlanner{capability: Capability{Backend: "vaapi", DeviceID: "vaapi-abc",
		RuntimeSelector: "/dev/dri/renderD128"}, found: true}
	if planner.results == nil {
		planner.results = &[]string{}
	}
	service := NewWithPlanner(repository, config, planner)
	service.clip = ffmpegGenerator{path: ffmpeg, probePath: probe}
	return service, repository
}

const flatH264Probe = `{"streams":[{"codec_type":"video","codec_name":"h264","profile":"High","pix_fmt":"yuv420p",` +
	`"width":1920,"height":1080,"disposition":{"default":1}}],"format":{"duration":"10.000000"}}`

// requireSoftwareRetry checks that a GPU-admitted run ended for a retry in a
// software slot, with code, after the given executors, and decoded nothing
// in software.
func requireSoftwareRetry(t *testing.T, err error, repository *generatedAssetRepositoryStub, code string,
	executors []string, ffmpeg string) {
	t.Helper()
	var runErr *RunError
	if !errors.As(err, &runErr) || runErr.Code != code || !runErr.Retryable || !runErr.SoftwareRetry ||
		repository.failedAssetCode != code || !slices.Equal(repository.executors, executors) {
		t.Fatalf("GPU-admitted run = %#v (%v), asset %q, executors %v; want a retryable %s for a software retry "+
			"after %v", runErr, err, repository.failedAssetCode, repository.executors, code, executors)
	}
	if payload, readErr := os.ReadFile(filepath.Join(filepath.Dir(ffmpeg), "args.log")); readErr == nil {
		for _, call := range strings.Split(strings.TrimSpace(string(payload)), "\n") {
			if call != "" && !strings.Contains(call, "-hwaccel") {
				t.Fatalf("a GPU-admitted attempt decoded in software: %q", call)
			}
		}
	}
}

// TestBreakerTrippedWhilePlanningEndsTheGPUAdmittedAttempt trips the breaker
// while the fingerprint plan is being built, after any check before it: the
// plan chooses software, and the GPU-admitted attempt ends instead of
// running it.
func TestBreakerTrippedWhilePlanningEndsTheGPUAdmittedAttempt(t *testing.T) {
	captureWarnings(t)
	ffmpeg, _ := fakeFrameFFmpeg(t, logArgsRule)
	planner := &boundaryPlanner{}
	var service *Service
	planner.onSense = func() {
		service.hardwareDecode.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	}
	service, repository := newBoundaryRun(t, ffmpeg, fakeProbe(t, flatH264Probe), Config{}, planner)
	_, err := service.Run(WithHardwareFingerprintAdmission(context.Background()), "fingerprint-asset", "job-1")
	requireSoftwareRetry(t, err, repository, "hardware_decode_stalled", nil, ffmpeg)
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(ffmpeg), "args.log")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("the attempt ran FFmpeg")
	}
}
