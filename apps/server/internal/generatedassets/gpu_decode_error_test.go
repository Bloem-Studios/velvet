package generatedassets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// gpuResetErrorRule makes the fake FFmpeg fail every hardware decode as one can
// after an i915 engine reset: an error line and exit 1, no stall.
const gpuResetErrorRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) echo '[AVHWFramesContext @ 0x1] Failed to sync surface 0x12: 1 (operation failed).' >&2; exit 1;; esac\n"

// gpuResetLimpRule prints a strong error and limps on, never exiting by
// itself.
const gpuResetLimpRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) echo '[hevc_qsv @ 0x1] Error during QSV decoding.: GPU Hang (-21)' >&2; exec sleep 30;; esac\n"

// recordingQuarantineStore keeps every stall written to it.
type recordingQuarantineStore struct {
	mu     sync.Mutex
	stalls []hardwarestall.FileStall
}

func (store *recordingQuarantineStore) RecordGPUFileStall(_ context.Context, stall hardwarestall.FileStall) (hardwarestall.QuarantineEntry, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.stalls = append(store.stalls, stall)
	return hardwarestall.QuarantineEntry{Decision: hardwarestall.DecisionPending, Revision: stall.Revision,
		Device: stall.Device}, nil
}

func (store *recordingQuarantineStore) GPUQuarantineState(context.Context) (map[string]hardwarestall.QuarantineEntry, int64, error) {
	return map[string]hardwarestall.QuarantineEntry{}, 0, nil
}

func (store *recordingQuarantineStore) MarkGPUFailing(_ context.Context, blobs []string, device string,
	revision int64) (map[string]hardwarestall.QuarantineEntry, error) {
	rows := make(map[string]hardwarestall.QuarantineEntry, len(blobs))
	for _, blob := range blobs {
		rows[blob] = hardwarestall.QuarantineEntry{Decision: hardwarestall.DecisionGPUFailing, Revision: revision,
			Device: device}
	}
	return rows, nil
}

func (store *recordingQuarantineStore) recorded() []hardwarestall.FileStall {
	store.mu.Lock()
	defer store.mu.Unlock()
	return append([]hardwarestall.FileStall(nil), store.stalls...)
}

// recordingBreaker is a process breaker whose quarantine list writes to a
// recordingQuarantineStore.
func recordingBreaker(t *testing.T) (*hardwarestall.Breaker, *recordingQuarantineStore) {
	t.Helper()
	store := &recordingQuarantineStore{}
	quarantine := hardwarestall.NewQuarantine(store)
	if err := quarantine.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(quarantine.Shutdown)
	shared := hardwarestall.New(0)
	shared.SetQuarantine(quarantine)
	return shared, store
}

// TestGPUResetErrorsCountAsHangEvidence checks that
// every hardware decode that prints a GPU reset error instead of stalling (a
// sprite tile, a thumbnail, a preview, a seek video, a rendition) ends as
// hang evidence that software redoes, never as damage; its file goes on the
// quarantine list as hardware_decode_error, so an administrator can tell it
// from a stall; the device keeps running for one file.
func TestGPUResetErrorsCountAsHangEvidence(t *testing.T) {
	captureWarnings(t)
	shortKillGrace(t, 200*time.Millisecond)
	ffmpeg, _ := fakeFrameFFmpeg(t, gpuResetErrorRule)
	launches := gpuDecodeLaunches(t)
	for _, test := range launches {
		t.Run(test.name, func(t *testing.T) {
			shared, store := recordingBreaker(t)
			generator := stalledHardwareGenerator(ffmpeg, &hardwareDecodeBreaker{shared: shared, stallTimeout: time.Minute})
			generator.source = hwgraph.Source{Codec: "hevc", Width: 7680, Height: 3840}
			ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-8k"})
			started := time.Now()
			err := test.launch(generator, ctx)
			if !errors.Is(err, errHardwareDecodeError) || !errors.Is(err, errHardwareDecodeStalled) ||
				errors.Is(err, errMediaDamaged) || time.Since(started) > 10*time.Second {
				t.Fatalf("a GPU reset error = %v after %s; want hang evidence software redoes", err, time.Since(started))
			}
			if code, retryable := classifyGenerationFailure(err); code != "hardware_decode_stalled" || !retryable ||
				contentInvalidCandidate(code) {
				t.Fatalf("failure = %s/%t", code, retryable)
			}
			shared.Wait()
			stalls := store.recorded()
			if !shared.FileExcluded("blob-8k") || len(stalls) != 1 {
				t.Fatalf("quarantined %t, recorded %+v", shared.FileExcluded("blob-8k"), stalls)
			}
			if stall := stalls[0]; stall.BlobID != "blob-8k" || stall.Trigger != hardwarestall.TriggerHardwareDecodeError ||
				stall.Operation != test.operation || stall.Device != "/dev/dri/renderD128" ||
				stall.Source != hardwarestall.SourceGeneratedAssets || stall.SourceClass != "hevc-unknown-beyond_uhd" {
				t.Fatalf("recorded %+v", stall)
			}
			if shared.Open("/dev/dri/renderD128") {
				t.Fatal("one file's reset error paused the device")
			}
		})
	}
}

// TestGPUResetErrorsOnSeveralFilesPauseTheDevice: as with stalls, the
// DeviceFileThreshold-th different file within the window pauses the device,
// with the reset error as its cause, and leaves every other device running.
func TestGPUResetErrorsOnSeveralFilesPauseTheDevice(t *testing.T) {
	captureWarnings(t)
	shortKillGrace(t, 200*time.Millisecond)
	shared, _ := recordingBreaker(t)
	ffmpeg, _ := fakeFrameFFmpeg(t, gpuResetErrorRule)
	generator := stalledHardwareGenerator(ffmpeg, &hardwareDecodeBreaker{shared: shared, stallTimeout: time.Minute})
	for index := range hardwarestall.DeviceFileThreshold {
		if shared.Open("/dev/dri/renderD128") {
			t.Fatalf("paused after %d files", index)
		}
		ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-" + string(rune('a'+index))})
		if _, err := generator.grabSpriteFrame(ctx, "scene.mp4", filepath.Join(t.TempDir(), "tile.jpg"), 1,
			GenerateThumbnailParams{Width: 160, Height: 90}); !errors.Is(err, errHardwareDecodeError) {
			t.Fatalf("file %d: %v", index, err)
		}
	}
	shared.Wait()
	state := shared.State()
	if len(state.Open) != 1 || state.Open[0].Device != "/dev/dri/renderD128" ||
		state.Open[0].Cause.Trigger != hardwarestall.TriggerHardwareDecodeError ||
		state.Open[0].Cause.DistinctFiles != hardwarestall.DeviceFileThreshold {
		t.Fatalf("state = %+v", state)
	}
	if reason := state.Open[0].Cause.Reason; !strings.Contains(reason, "Failed to sync surface") ||
		strings.Contains(reason, "stall timeout") {
		t.Fatalf("pause reason = %q", reason)
	}
	if shared.Open(hardwarestall.DeviceKey("nvidia", "0")) {
		t.Fatal("another device was paused")
	}
}

// TestALimpingGPUDecodeIsStoppedAtItsFirstResetError: a decode that prints
// the error and keeps running is killed at once, long before its stall
// timer, and is not reported as a stall.
func TestALimpingGPUDecodeIsStoppedAtItsFirstResetError(t *testing.T) {
	captureWarnings(t)
	shortKillGrace(t, 200*time.Millisecond)
	shared, store := recordingBreaker(t)
	breaker := &hardwareDecodeBreaker{shared: shared, stallTimeout: time.Minute}
	ffmpeg, _ := fakeFrameFFmpeg(t, gpuResetLimpRule)
	ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-8k"})
	started := time.Now()
	_, err := stalledHardwareGenerator(ffmpeg, breaker).grabSpriteFrame(ctx, "scene.mp4",
		filepath.Join(t.TempDir(), "tile.jpg"), 1, GenerateThumbnailParams{Width: 160, Height: 90})
	if !errors.Is(err, errHardwareDecodeError) || time.Since(started) > 10*time.Second {
		t.Fatalf("limping decode = %v after %s", err, time.Since(started))
	}
	shared.Wait()
	if stalls := store.recorded(); len(stalls) != 1 || stalls[0].Trigger != hardwarestall.TriggerHardwareDecodeError {
		t.Fatalf("recorded %+v", stalls)
	}
}

// TestSoftwareDecodesNeverCountGPUErrors: the same text from a software decode,
// or from a hardware decode with no breaker to report to, trips nothing.
func TestSoftwareDecodesNeverCountGPUErrors(t *testing.T) {
	captureWarnings(t)
	shared, store := recordingBreaker(t)
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpeg, []byte("#!/bin/sh\necho 'Failed to sync surface 0x1: 1 (operation failed).' >&2\nexit 1\n"),
		0o700); err != nil {
		t.Fatal(err)
	}
	ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-1080p"})
	breaker := &hardwareDecodeBreaker{shared: shared}
	software := ffmpegGenerator{path: ffmpeg, decode: breaker}
	if _, err := software.grabSpriteFrame(ctx, "scene.mp4", filepath.Join(t.TempDir(), "tile.jpg"), 1,
		GenerateThumbnailParams{Width: 160, Height: 90}); err == nil || errors.Is(err, errHardwareDecodeStalled) {
		t.Fatalf("software tile = %v; want a plain failure", err)
	}
	shared.Wait()
	if shared.FileExcluded("blob-1080p") || len(store.recorded()) != 0 {
		t.Fatal("a software decode was counted as GPU hang evidence")
	}
}

// TestRunRedoesAGPUResetErrorInSoftware: Service.Run sends an attempt that
// ended with a GPU reset error to the software executor in the same attempt,
// as it does a stall, without blaming the device's executor health.
func TestRunRedoesAGPUResetErrorInSoftware(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	var results []string
	resetErr := hardwareDecodeErrorFor("thumbnail decode", hardwarestall.DecodeError{Signature: "vaapi_sync_surface",
		Line: "Failed to sync surface 0x12: 1 (operation failed)."})
	planner := recordingPlanner{results: &results, staticPlanner: staticPlanner{executors: []PlannedExecutor{
		{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg", Generator: generatedAssetGeneratorStub{err: resetErr}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg fallback")}},
	}}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
	asset, err := service.Run(context.Background(), "asset-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) ||
		repository.failedAttemptCode != "hardware_decode_stalled" {
		t.Fatalf("reset attempt = %#v, %#v, %v", asset, repository, err)
	}
	for _, result := range results {
		if strings.HasPrefix(result, "vaapi:") {
			t.Fatalf("executor health results = %v, want none for the device", results)
		}
	}
}

// gpuDecodeLaunch starts one kind of generated hardware decode on a
// generator.
type gpuDecodeLaunch struct {
	name, operation string
	launch          func(ffmpegGenerator, context.Context) error
}

// gpuDecodeLaunches is every generated hardware decode path: a sprite tile, a
// thumbnail, a preview, a seek video and a rendition.
func gpuDecodeLaunches(t *testing.T) []gpuDecodeLaunch {
	t.Helper()
	output := func(name string) string { return filepath.Join(t.TempDir(), name) }
	rendition := GenerateThumbnailParams{AssetType: "transcoded_rendition", Width: 1920, Height: 960,
		StreamPlan: transcode.Plan{Intent: transcode.IntentTranscode,
			Video: transcode.Stream{Action: transcode.ActionTranscode}, Audio: transcode.Stream{Action: transcode.ActionOmit},
			Subtitle: transcode.Stream{Action: transcode.ActionOmit}}}
	return []gpuDecodeLaunch{
		{"sprite tile", hardwarestall.OperationSprite, func(generator ffmpegGenerator, ctx context.Context) error {
			_, err := generator.grabSpriteFrame(ctx, "scene.mp4", output("tile.jpg"), 1, GenerateThumbnailParams{Width: 160, Height: 90})
			return err
		}},
		{"thumbnail", hardwarestall.OperationThumbnail, func(generator ffmpegGenerator, ctx context.Context) error {
			return generator.Generate(ctx, "scene.mp4", output("cover.jpg"), GenerateThumbnailParams{AssetType: "thumbnail",
				Width: 640, Height: 360, TimestampMS: 1000})
		}},
		{"preview", hardwarestall.OperationPreview, func(generator ffmpegGenerator, ctx context.Context) error {
			return generator.generatePreviewParts(ctx, "scene.mp4", output("preview.mp4"),
				GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
					SegmentMS: 1000, SegmentStarts: []int64{0, 5000}}, hardwarestall.OperationPreview, segmentedPreviewArgs)
		}},
		{"seek video", hardwarestall.OperationSeekVideo, func(generator ffmpegGenerator, ctx context.Context) error {
			return generator.runSeekVideo(ctx, []string{"-hwaccel", "vaapi", "-i", "scene.mp4", "-y", output("seek.mp4")})
		}},
		{"rendition", "transcoded_rendition", func(generator ffmpegGenerator, ctx context.Context) error {
			// A rendition is not watched for stalls; it reports to the breaker
			// whose quarantine list it obeys at launch.
			generator.decode, generator.gate = nil, generator.decode
			return generator.generateTranscodedRendition(ctx, "scene.mp4", output("rendition.mp4"), rendition)
		}},
	}
}
