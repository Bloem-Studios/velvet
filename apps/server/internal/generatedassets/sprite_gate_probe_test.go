package generatedassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// forbiddenProbe is an FFprobe that must not run: it leaves a mark and
// fails. probeRan reports whether it ran.
func forbiddenProbe(t *testing.T) (path string, probeRan func() bool) {
	t.Helper()
	directory := t.TempDir()
	path, mark := filepath.Join(directory, "ffprobe"), filepath.Join(directory, "probed")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n: > '"+mark+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, func() bool {
		_, err := os.Stat(mark)
		return err == nil
	}
}

// spriteGateParams is a 2x2 sprite whose interval allows the single pass.
func spriteGateParams() GenerateThumbnailParams {
	return GenerateThumbnailParams{Width: 32, Height: 18, IntervalMS: 10_000, Columns: 2, Rows: 2, DurationMS: 40_000}
}

// TestASpriteGateUsesTheStoredInspectionWithoutProbing: a software sprite
// whose job carries the source's inspected codec decides its single pass
// from it and never runs FFprobe. A codec the pass is not for
// still takes the per-tile loop, and the gate line names the asset, the
// blob, the container and where the codec came from, never the file.
func TestASpriteGateUsesTheStoredInspectionWithoutProbing(t *testing.T) {
	inspected := func(codec string) GenerateThumbnailParams {
		params := spriteGateParams()
		params.inspected = storage.InspectedVideo{Container: "mov,mp4,m4a,3gp,3g2,mj2", Codec: codec}
		params.assetID, params.blobID = "sprite-asset", "source-blob"
		return params
	}
	t.Run("an inter-frame codec keeps the pass", func(t *testing.T) {
		logs := captureInfo(t)
		probe, probeRan := forbiddenProbe(t)
		ffmpeg, _ := fakeFrameFFmpeg(t, spritePassRule(writeTiles(4, "0", "exit 0")))
		generator := ffmpegGenerator{path: ffmpeg, probePath: probe}
		if err := generator.generateSprite(context.Background(), "scene.mp4", filepath.Join(t.TempDir(), "sprite.jpg"),
			inspected("h264")); err != nil {
			t.Fatal(err)
		}
		if probeRan() {
			t.Fatal("the gate ran FFprobe for a codec the inspection stored")
		}
		if passes, tiles := spriteCalls(t, ffmpeg); passes != 1 || tiles != 0 || strings.Contains(logs.String(), "on its own") {
			t.Fatalf("passes %d, tiles %d, log %s; want the one pass", passes, tiles, logs)
		}
	})
	t.Run("an intra-only codec takes the loop", func(t *testing.T) {
		logs := captureInfo(t)
		probe, probeRan := forbiddenProbe(t)
		ffmpeg, _ := fakeFrameFFmpeg(t, spritePassRule(writeTiles(4, "0", "exit 0")))
		generator := ffmpegGenerator{path: ffmpeg, probePath: probe}
		if err := generator.generateSprite(context.Background(), "scene.mp4", filepath.Join(t.TempDir(), "sprite.jpg"),
			inspected("mjpeg")); err != nil {
			t.Fatal(err)
		}
		if probeRan() {
			t.Fatal("the gate ran FFprobe for a codec the inspection stored")
		}
		if passes, tiles := spriteCalls(t, ffmpeg); passes != 0 || tiles != 4 {
			t.Fatalf("passes %d, tiles %d; want the per-tile loop only", passes, tiles)
		}
		log := logs.String()
		want := `reason=not_inter_frame_codec interval_ms=10000 codec=mjpeg codec_source=inspection ` +
			`container=mov,mp4,m4a,3gp,3g2,mj2 asset_id=sprite-asset blob_id=source-blob`
		if !strings.Contains(log, want) || strings.Contains(log, "scene.mp4") || strings.Contains(log, "error_class") {
			t.Fatalf("log = %s; want a gate line with %s and no file name", log, want)
		}
	})
	t.Run("a hardware probe's layout stays what the gate trusts", func(t *testing.T) {
		captureWarnings(t)
		logs := captureInfo(t)
		fastSpritePassPolls(t)
		breaker := &hardwareDecodeBreaker{shared: hardwarestall.New(0), stallTimeout: 5 * time.Second}
		ffmpeg, _ := fakeFrameFFmpeg(t, spritePassRule(writeTiles(4, "0", "exit 0")))
		generator := stalledHardwareGenerator(ffmpeg, breaker)
		generator.source = hwgraph.Source{Codec: "prores"}
		if err := generator.generateSprite(context.Background(), "scene.mp4", filepath.Join(t.TempDir(), "sprite.jpg"),
			inspected("h264")); err != nil {
			t.Fatal(err)
		}
		if passes, tiles := spriteCalls(t, ffmpeg); passes != 0 || tiles != 4 {
			t.Fatalf("passes %d, tiles %d; want the loop the probed layout asks for", passes, tiles)
		}
		if log := logs.String(); !strings.Contains(log, "codec=prores codec_source=layout") {
			t.Fatalf("log = %s; want the probed layout's codec", log)
		}
	})
	t.Run("a hardware sprite whose layout read no codec ignores the inspection and does not probe again", func(t *testing.T) {
		captureWarnings(t)
		logs := captureInfo(t)
		fastSpritePassPolls(t)
		previous := spriteGateProbe
		t.Cleanup(func() { spriteGateProbe = previous })
		spriteGateProbe = func(context.Context, string, string, time.Duration) (videoLayout, error) {
			t.Error("a hardware sprite probed again while holding the device's background permit")
			return videoLayout{}, nil
		}
		breaker := &hardwareDecodeBreaker{shared: hardwarestall.New(0), stallTimeout: 5 * time.Second}
		ffmpeg, _ := fakeFrameFFmpeg(t, spritePassRule(writeTiles(4, "0", "exit 0")))
		generator := stalledHardwareGenerator(ffmpeg, breaker)
		generator.probePath, _ = forbiddenProbe(t)
		if err := generator.generateSprite(context.Background(), "scene.mp4", filepath.Join(t.TempDir(), "sprite.jpg"),
			inspected("h264")); err != nil {
			t.Fatal(err)
		}
		if passes, tiles := spriteCalls(t, ffmpeg); passes != 0 || tiles != 4 {
			t.Fatalf("passes %d, tiles %d; want the per-tile loop: the GPU trust check never saw a codec", passes, tiles)
		}
		if log := logs.String(); !strings.Contains(log, "reason=unknown_codec") || strings.Contains(log, "codec_source=inspection") {
			t.Fatalf("log = %s; want unknown_codec without the stored codec", log)
		}
	})
}

// TestASpriteGateProbeThatTimesOutIsNotAnUnknownCodec: a software sprite
// with no stored codec probes with a bound longer than the 5s layout probes
// allow, and a probe that outlasts it is logged as a timeout, not as an
// unknown codec. The sprite still completes with the loop.
func TestASpriteGateProbeThatTimesOutIsNotAnUnknownCodec(t *testing.T) {
	logs := captureInfo(t)
	previous := spriteGateProbe
	t.Cleanup(func() { spriteGateProbe = previous })
	var bound time.Duration
	spriteGateProbe = func(ctx context.Context, probePath, input string, timeout time.Duration) (videoLayout, error) {
		bound = timeout
		// The probe outlasts its bound, as on a slow filesystem with a
		// cold cache: the real probe, with a blocking FFprobe and its
		// bound shrunk for the test.
		return probeVideoLayoutWithin(ctx, blockingProbe(t), input, 20*time.Millisecond)
	}
	ffmpeg, _ := fakeFrameFFmpeg(t, spritePassRule(writeTiles(4, "0", "exit 0")))
	params := spriteGateParams()
	params.assetID, params.blobID = "sprite-asset", "source-blob"
	if err := (ffmpegGenerator{path: ffmpeg}).generateSprite(context.Background(), "scene.mp4",
		filepath.Join(t.TempDir(), "sprite.jpg"), params); err != nil {
		t.Fatalf("sprite = %v", err)
	}
	if bound != spriteGateProbeTimeout || bound <= videoLayoutProbeTimeout {
		t.Fatalf("gate probe bound = %s; want %s, longer than %s", bound, spriteGateProbeTimeout, videoLayoutProbeTimeout)
	}
	if passes, tiles := spriteCalls(t, ffmpeg); passes != 0 || tiles != 4 {
		t.Fatalf("passes %d, tiles %d; want the per-tile loop only", passes, tiles)
	}
	log := logs.String()
	if !strings.Contains(log, "reason=probe_timeout") || !strings.Contains(log, "error_class=timeout") ||
		!strings.Contains(log, "asset_id=sprite-asset blob_id=source-blob") || strings.Contains(log, "unknown_codec") {
		t.Fatalf("log = %s; want a probe_timeout gate line", log)
	}
}

// blockingProbe is an FFprobe that never answers until it is killed.
func blockingProbe(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffprobe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestALayoutProbeTellsItsOwnTimeoutFromTheCallersEnd: the probe's own
// bound ending it is errProbeTimedOut; its caller's end is not, so a job
// that ended is never logged as a slow filesystem.
func TestALayoutProbeTellsItsOwnTimeoutFromTheCallersEnd(t *testing.T) {
	probe := blockingProbe(t)
	_, err := probeVideoLayoutWithin(context.Background(), probe, "scene.mp4", 20*time.Millisecond)
	if !errors.Is(err, errProbeTimedOut) || classifyProbeFailure(err) != "timeout" {
		t.Fatalf("probe = %v (%s); want its own timeout", err, classifyProbeFailure(err))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := probeVideoLayoutWithin(ctx, probe, "scene.mp4", time.Minute); err == nil || errors.Is(err, errProbeTimedOut) {
		t.Fatalf("probe of an ended job = %v; want its end, not a timeout", err)
	}
	_, err = probeVideoLayoutWithin(context.Background(), filepath.Join(t.TempDir(), "ffprobe"), "scene.mp4", time.Minute)
	if class := classifyProbeFailure(err); class != "not_found" {
		t.Fatalf("missing FFprobe class = %s (%v); want not_found", class, err)
	}
	failing, _ := forbiddenProbe(t)
	_, err = probeVideoLayoutWithin(context.Background(), failing, "scene.mp4", time.Minute)
	if class := classifyProbeFailure(err); class != "exit_status" {
		t.Fatalf("failing FFprobe class = %s (%v); want exit_status", class, err)
	}
}

// paramsCapturingGenerator records the parameters it was asked to generate
// with and fails, so nothing is published.
type paramsCapturingGenerator struct{ params *GenerateThumbnailParams }

func (generator paramsCapturingGenerator) Generate(_ context.Context, _, _ string, params GenerateThumbnailParams) error {
	*generator.params = params
	return errors.New("captured")
}

// TestASpriteJobHandsItsClaimsInspectionToTheGenerator: Run passes the
// inspection a sprite's claim carried, and the asset and blob it is for, to
// the generator.
func TestASpriteJobHandsItsClaimsInspectionToTheGenerator(t *testing.T) {
	sourceRoot := t.TempDir()
	contents := []byte("cataloged source")
	if err := os.WriteFile(filepath.Join(sourceRoot, "source.mp4"), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(contents)
	inspected := storage.InspectedVideo{Container: "matroska,webm", Codec: "hevc"}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "sprite-asset", BlobID: "source-blob", Type: string(storage.SeekAssetSprite),
			Parameters: []byte(`{"width":32,"height":18,"intervalMs":10000,"columns":2,"rows":2,"durationMs":40000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "sprite-asset.jpg", SourceSHA256: hex.EncodeToString(digest[:]), Inspected: inspected,
	}}
	var captured GenerateThumbnailParams
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
		Timeout: time.Second}, paramsCapturingGenerator{params: &captured})
	_, _ = service.Run(context.Background(), "sprite-asset", "job-1")
	if captured.inspected != inspected || captured.assetID != "sprite-asset" || captured.blobID != "source-blob" {
		t.Fatalf("generator params inspected=%#v asset=%q blob=%q; want the claim's", captured.inspected,
			captured.assetID, captured.blobID)
	}
}
