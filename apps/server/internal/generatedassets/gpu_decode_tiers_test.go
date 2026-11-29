package generatedassets

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// gpuBadPictureRule makes the fake FFmpeg fail every hardware decode as
// Intel's driver does for a picture it cannot decode, on a healthy GPU too:
// VA status 23 (VA_STATUS_ERROR_DECODING_ERROR), then FFmpeg's hwaccel line.
const gpuBadPictureRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) echo '[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).' >&2; " +
	"echo '[hevc @ 0x1] hardware accelerator failed to decode picture' >&2; exit 1;; esac\n"

// softwareRedoGenerator stands for a software executor: it runs script, a
// software FFmpeg stand-in, the way every software decode is launched
// (runKillableCommand), and writes a JPEG.
type softwareRedoGenerator struct{ script string }

func (generator softwareRedoGenerator) Generate(ctx context.Context, _, output string, _ GenerateThumbnailParams) error {
	command := exec.CommandContext(ctx, generator.script)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := runKillableCommand(ctx, command); err != nil {
		return err
	}
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 64, 36)), nil); err != nil {
		return err
	}
	return os.WriteFile(output, picture.Bytes(), 0o600)
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "software-ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// gpuEndAfterErrorRule makes the fake FFmpeg fail every hardware decode with
// the VAAPI begin failure and the follow-on FFmpeg prints as it ends the
// abandoned picture.
const gpuEndAfterErrorRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) echo '[hevc @ 0x1] Failed to begin picture decode issue: 23 (internal decoding error).' >&2; " +
	"echo '[hevc @ 0x1] Failed to end picture decode after error: 23 (internal decoding error).' >&2; exit 1;; esac\n"

// TestAWeakGPUDecodeErrorOnlyRedoesItsOperationInSoftware:
// a
// picture the GPU failed (VA status 23, the hwaccel line, a begin failure and
// its end-after-error follow-on, all of which a damaged file prints on a
// healthy GPU too) ends every generated hardware decode path as work software
// redoes, and nothing more: the file is never quarantined, no stall is
// recorded, and however many files print it the device never pauses.
func TestAWeakGPUDecodeErrorOnlyRedoesItsOperationInSoftware(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	for rule, signature := range map[string]string{gpuBadPictureRule: "vaapi_end_picture", gpuEndAfterErrorRule: "vaapi_begin_picture"} {
		ffmpeg, _ := fakeFrameFFmpeg(t, rule)
		for _, test := range gpuDecodeLaunches(t) {
			t.Run(signature+"/"+test.name, func(t *testing.T) {
				warnings := captureWarnings(t)
				shared, store := recordingBreaker(t)
				generator := stalledHardwareGenerator(ffmpeg, &hardwareDecodeBreaker{shared: shared, stallTimeout: time.Minute})
				generator.source = eightKHEVC
				blobs := make([]string, 0, hardwarestall.DeviceFileThreshold)
				for index := range hardwarestall.DeviceFileThreshold {
					blob := "blob-" + string(rune('a'+index))
					blobs = append(blobs, blob)
					err := test.launch(generator, hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: blob}))
					if !errors.Is(err, errHardwareDecodeError) || !errors.Is(err, errHardwareDecodeStalled) || errors.Is(err, errMediaDamaged) {
						t.Fatalf("file %d: a weak GPU error = %v; want work software redoes", index, err)
					}
				}
				shared.Wait()
				if stalls := store.recorded(); len(stalls) != 0 {
					t.Fatalf("a weak GPU error recorded %+v", stalls)
				}
				for _, blob := range blobs {
					if shared.FileExcluded(blob) {
						t.Fatalf("a weak GPU error quarantined %s", blob)
					}
				}
				if state := shared.State(); len(state.Open) != 0 || shared.Open("/dev/dri/renderD128") {
					t.Fatalf("weak GPU errors paused the device: %+v", state)
				}
				if log := warnings.String(); !strings.Contains(log, "signature="+signature) ||
					!strings.Contains(log, "tier=weak") || !strings.Contains(log, "outcome=software_redo") {
					t.Fatalf("the weak error's log line = %q", log)
				}
			})
		}
	}
}

// TestASoftwareRedoNeverMakesAWeakGPUDecodeErrorCount:
// a job
// whose GPU decode printed a weak error finishes in software, and nothing is
// blamed whether software reports damage or decodes cleanly (a clean
// software run is no proof: software can skip or blank the picture the GPU
// failed). A strong error is blamed at once, whatever software then says.
func TestASoftwareRedoNeverMakesAWeakGPUDecodeErrorCount(t *testing.T) {
	for _, test := range []struct {
		name, hardwareRule, software string
		blamed                       bool
	}{
		{"status 23, software reports damage", gpuBadPictureRule,
			"echo '[hevc @ 0x1] Invalid NAL unit size (1234 > 99).' >&2\nexit 0\n", false},
		{"status 23, software decodes cleanly", gpuBadPictureRule, "exit 0\n", false},
		{"end after error, software decodes cleanly", gpuEndAfterErrorRule, "exit 0\n", false},
		{"strong error, software reports damage", gpuResetErrorRule,
			"echo '[hevc @ 0x1] Invalid NAL unit size (1234 > 99).' >&2\nexit 0\n", true},
		{"strong error, software decodes cleanly", gpuResetErrorRule, "exit 0\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			captureWarnings(t)
			shortKillGrace(t, 200*time.Millisecond)
			shared, store := recordingBreaker(t)
			mediaRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
				Asset: storage.GeneratedAsset{ID: "asset-1", Type: "thumbnail", BlobID: "blob-8k",
					Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
				Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
				StorageKey: "asset-1.jpg",
			}}
			ffmpeg, _ := fakeFrameFFmpeg(t, test.hardwareRule)
			planner := staticPlanner{executors: []PlannedExecutor{
				{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg",
					Generator: ffmpegGenerator{path: ffmpeg, hwaccel: "vaapi", device: "/dev/dri/renderD128"}},
				{Name: "software", Generator: softwareRedoGenerator{script: writeScript(t, test.software)}},
			}}
			service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir(), HardwareStall: shared}, planner)
			asset, err := service.Run(context.Background(), "asset-1", "job-1")
			if err != nil || asset.Status != string(storage.GeneratedAssetReady) {
				t.Fatalf("run = %#v, %v; want software to finish the thumbnail", asset, err)
			}
			shared.Wait()
			stalls := store.recorded()
			if shared.FileExcluded("blob-8k") != test.blamed || len(stalls) != map[bool]int{false: 0, true: 1}[test.blamed] {
				t.Fatalf("quarantined %t, recorded %+v; want blamed %t", shared.FileExcluded("blob-8k"), stalls, test.blamed)
			}
			if test.blamed && (stalls[0].Trigger != hardwarestall.TriggerHardwareDecodeError ||
				stalls[0].Device != "/dev/dri/renderD128" || stalls[0].Operation != hardwarestall.OperationThumbnail) {
				t.Fatalf("recorded %+v", stalls[0])
			}
			if shared.Open("/dev/dri/renderD128") {
				t.Fatal("one file paused the device")
			}
		})
	}
}

// TestAYieldWhileAStallIsDecidedIsNeverBlamed:
// a stall
// watchdog (a watched decode's stall timer, a seek video's progress
// watchdog) that has fired, and is about to publish the stall, loses to a
// yield that lands first: the decode ends as a yield software redoes, its
// file is not quarantined and the device counts nothing. The hook holds the
// watchdog in that window until playback's request has cancelled the decode,
// so the interleaving is forced, not timed.
func TestAYieldWhileAStallIsDecidedIsNeverBlamed(t *testing.T) {
	captureWarnings(t)
	shortKillGrace(t, 300*time.Millisecond)
	for _, test := range []struct {
		name   string
		launch func(ffmpegGenerator, context.Context) error
	}{
		{"sprite tile", func(generator ffmpegGenerator, ctx context.Context) error {
			_, err := generator.grabSpriteFrame(ctx, "scene.mp4", filepath.Join(t.TempDir(), "tile.jpg"), 1,
				GenerateThumbnailParams{Width: 160, Height: 90})
			return err
		}},
		{"seek video", func(generator ffmpegGenerator, ctx context.Context) error {
			return generator.runSeekVideo(ctx, []string{"-hwaccel", "vaapi", "-i", "scene.mp4", "-y",
				filepath.Join(t.TempDir(), "seek.mp4")})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			shared, store := recordingBreaker(t)
			shared.DecodeSlots().SetVendorResolver(func(string) hardwarestall.Vendor { return hardwarestall.VendorIntel })
			ffmpeg, _ := fakeFrameFFmpeg(t, hardwareExitsOnKillRule)
			breaker := &hardwareDecodeBreaker{shared: shared, stallTimeout: 100 * time.Millisecond}
			playback := make(chan func(), 1)
			var hooked atomic.Int32
			breaker.beforeStallTrip = func(decodeCtx context.Context) {
				hooked.Add(1)
				go func() {
					release, err := shared.DecodeSlots().AcquireInteractive(context.Background(), "/dev/dri/renderD128",
						hardwarestall.DecodeClassHEVCBeyondUHD, 2*hardwarestall.KillGrace)
					if err != nil {
						release = func() {}
					}
					playback <- release
				}()
				<-decodeCtx.Done()
				if !yieldedFor(decodeCtx) {
					t.Errorf("the decode ended for %v before the yield", context.Cause(decodeCtx))
				}
			}
			generator := stalledHardwareGenerator(ffmpeg, breaker)
			generator.source = eightKHEVC
			ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-8k"})
			err := test.launch(generator, ctx)
			release := <-playback
			defer release()
			if hooked.Load() != 1 {
				t.Fatalf("the watchdog reached its stall %d times; want once", hooked.Load())
			}
			if !errors.Is(err, errDecodeYielded) {
				t.Fatalf("the decode = %v; want a yield", err)
			}
			shared.Wait()
			if stalls := store.recorded(); len(stalls) != 0 || shared.FileExcluded("blob-8k") ||
				shared.Open("/dev/dri/renderD128") {
				t.Fatalf("a yield that landed while the stall was decided was blamed: %+v", stalls)
			}
		})
	}
}

// TestAStallTakesOnlyWhenNothingCancelledTheDecodeFirst: a yield or a GPU
// error the decode already printed, landing first, keeps its meaning, so the
// stall timer does not blame the decode; a job cancelled first whose decode is
// still running at the timer is still a stall; a yield landing after the stall
// changes nothing.
func TestAStallTakesOnlyWhenNothingCancelledTheDecodeFirst(t *testing.T) {
	breaker := &hardwareDecodeBreaker{}
	for _, test := range []struct {
		name   string
		before func(parent context.CancelFunc, cancel context.CancelCauseFunc)
		want   bool
	}{
		{"nothing before", func(context.CancelFunc, context.CancelCauseFunc) {}, true},
		{"a yield before", func(_ context.CancelFunc, cancel context.CancelCauseFunc) { cancel(errDecodeYielded) }, false},
		{"a GPU error before", func(_ context.CancelFunc, cancel context.CancelCauseFunc) { cancel(errHardwareDecodeError) }, false},
		{"the job cancelled before", func(parent context.CancelFunc, _ context.CancelCauseFunc) { parent() }, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			decodeCtx, cancel := context.WithCancelCause(parent)
			defer cancel(nil)
			test.before(cancelParent, cancel)
			if got := breaker.publishStall(decodeCtx, cancel); got != test.want {
				t.Fatalf("publishStall = %v; want %v (cause %v)", got, test.want, context.Cause(decodeCtx))
			}
		})
	}
	t.Run("a yield after the stall", func(t *testing.T) {
		decodeCtx, cancel := context.WithCancelCause(context.Background())
		if !breaker.publishStall(decodeCtx, cancel) {
			t.Fatal("a stall with nothing before it did not take")
		}
		cancel(errDecodeYielded)
		if yieldedFor(decodeCtx) {
			t.Fatal("a yield after the stall replaced it")
		}
	})
}

// yieldThenResetRule makes every hardware decode run until it is killed,
// and print a strong GPU reset error as it dies, from a child that outlives
// the kill by a moment (an FFmpeg torn down mid-decode can print one).
const yieldThenResetRule = logArgsRule +
	"case \" $* \" in *\" -hwaccel \"*) parent=$$; " +
	"( while kill -0 $parent 2>/dev/null; do sleep 0.02; done; " +
	"echo '[AVHWFramesContext @ 0x1] Failed to sync surface 0x12: 1 (operation failed).' >&2 ) & " +
	"exec sleep 30;; esac\n"

// TestADecodeStoppedForPlaybackIsNeverBlamed: a generated decode stopped so
// that playback could have its slot ends as a yield software redoes, even
// when its FFmpeg prints a strong GPU error as it is killed: the file is not
// quarantined and the device counts nothing. So for a watched decode, a seek
// video and a rendition.
func TestADecodeStoppedForPlaybackIsNeverBlamed(t *testing.T) {
	captureWarnings(t)
	shortKillGrace(t, 300*time.Millisecond)
	rendition := GenerateThumbnailParams{AssetType: "transcoded_rendition", Width: 1920, Height: 960,
		StreamPlan: transcode.Plan{Intent: transcode.IntentTranscode,
			Video: transcode.Stream{Action: transcode.ActionTranscode}, Audio: transcode.Stream{Action: transcode.ActionOmit},
			Subtitle: transcode.Stream{Action: transcode.ActionOmit}}}
	for _, test := range []struct {
		name   string
		launch func(ffmpegGenerator, context.Context) error
	}{
		{"sprite tile", func(generator ffmpegGenerator, ctx context.Context) error {
			_, err := generator.grabSpriteFrame(ctx, "scene.mp4", filepath.Join(t.TempDir(), "tile.jpg"), 1,
				GenerateThumbnailParams{Width: 160, Height: 90})
			return err
		}},
		{"seek video", func(generator ffmpegGenerator, ctx context.Context) error {
			return generator.runSeekVideo(ctx, []string{"-hwaccel", "vaapi", "-i", "scene.mp4", "-y",
				filepath.Join(t.TempDir(), "seek.mp4")})
		}},
		{"rendition", func(generator ffmpegGenerator, ctx context.Context) error {
			generator.decode, generator.gate = nil, generator.decode
			return generator.generateTranscodedRendition(ctx, "scene.mp4", filepath.Join(t.TempDir(), "rendition.mp4"), rendition)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			shared, store := recordingBreaker(t)
			shared.DecodeSlots().SetVendorResolver(func(string) hardwarestall.Vendor { return hardwarestall.VendorIntel })
			ffmpeg, _ := fakeFrameFFmpeg(t, yieldThenResetRule)
			generator := stalledHardwareGenerator(ffmpeg, &hardwareDecodeBreaker{shared: shared, stallTimeout: time.Minute})
			generator.source = eightKHEVC
			ctx := hardwarestall.WithFile(context.Background(), hardwarestall.File{BlobID: "blob-8k"})
			done := make(chan error, 1)
			go func() { done <- test.launch(generator, ctx) }()
			waitForSlotHolder(t, shared)
			waitForHardwareCall(t, ffmpeg)
			playback, err := shared.DecodeSlots().AcquireInteractive(context.Background(), "/dev/dri/renderD128",
				hardwarestall.DecodeClassHEVCBeyondUHD, 2*hardwarestall.KillGrace)
			if err != nil {
				t.Fatal(err)
			}
			defer playback()
			err = <-done
			if !errors.Is(err, errDecodeYielded) || errors.Is(err, errHardwareDecodeError) {
				t.Fatalf("the stopped decode = %v; want a yield, never a GPU error", err)
			}
			// Give the dying FFmpeg's line time to be read, as it would be.
			time.Sleep(100 * time.Millisecond)
			shared.Wait()
			if stalls := store.recorded(); len(stalls) != 0 || shared.FileExcluded("blob-8k") ||
				shared.Open("/dev/dri/renderD128") {
				t.Fatalf("a yield was blamed: %+v", stalls)
			}
		})
	}
}

// waitForSlotHolder waits until a decode holds renderD128's beyond-UHD HEVC
// slot.
func waitForSlotHolder(t *testing.T, shared *hardwarestall.Breaker) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		limits := shared.DecodeSlots().Limits([]string{"/dev/dri/renderD128"})
		if len(limits) == 1 && limits[0].InUse == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the decode never took the slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForHardwareCall waits until the fake FFmpeg has started a hardware
// decode, and a moment more for it to reach its decode.
func waitForHardwareCall(t *testing.T, ffmpeg string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for hardwareCalls(argsLog(t, ffmpeg)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the hardware decode never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
}
