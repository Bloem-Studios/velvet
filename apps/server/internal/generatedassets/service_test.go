package generatedassets

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

type generatedAssetRepositoryStub struct {
	work                storage.GeneratedAssetWork
	completed           bool
	failed              bool
	cancelled           bool
	completedStorageKey string
	completedChecksum   string
	completedSize       int64
	executors           []string
	failedAttempts      int
	failedAttemptCode   string
	failedAssetCode     string
	failedAssetMessage  string
	fingerprints        []storage.MediaFingerprintInput
	claimErr            error
	// completedTone is the image tone a PNG still completed with, and
	// completedWithTone whether it completed through that path.
	completedTone     string
	completedWithTone bool
}

func (repository *generatedAssetRepositoryStub) StartGeneratedAssetAttempt(_ context.Context, _, _, executor, _ string) error {
	repository.executors = append(repository.executors, executor)
	return nil
}
func (repository *generatedAssetRepositoryStub) FailGeneratedAssetAttempt(_ context.Context, _, _, code, _ string) error {
	repository.failedAttempts++
	repository.failedAttemptCode = code
	return nil
}

func (repository *generatedAssetRepositoryStub) ClaimGeneratedAsset(context.Context, string, string) (storage.GeneratedAssetWork, error) {
	return repository.work, repository.claimErr
}
func (repository *generatedAssetRepositoryStub) CompleteGeneratedAsset(_ context.Context, _, _, storageKey, checksum string, size int64) (storage.GeneratedAsset, error) {
	repository.completed = true
	repository.completedStorageKey = storageKey
	repository.completedChecksum = checksum
	repository.completedSize = size
	asset := repository.work.Asset
	asset.Status = string(storage.GeneratedAssetReady)
	asset.Checksum = checksum
	return asset, nil
}
func (repository *generatedAssetRepositoryStub) CompleteGeneratedAssetWithImageTone(ctx context.Context,
	assetID, jobID, storageKey, checksum string, size int64, tone string) (storage.GeneratedAsset, error) {
	repository.completedTone, repository.completedWithTone = tone, true
	return repository.CompleteGeneratedAsset(ctx, assetID, jobID, storageKey, checksum, size)
}
func (repository *generatedAssetRepositoryStub) CompleteGeneratedAssetWithFingerprints(ctx context.Context,
	assetID, jobID, storageKey, checksum string, size int64, _ string,
	fingerprints []storage.MediaFingerprintInput) (storage.GeneratedAsset, error) {
	repository.fingerprints = append([]storage.MediaFingerprintInput(nil), fingerprints...)
	return repository.CompleteGeneratedAsset(ctx, assetID, jobID, storageKey, checksum, size)
}

func TestStashPHashFrameDimensionsAreBoundedBeforeDecode(t *testing.T) {
	for _, item := range []struct {
		width, height int
		valid         bool
	}{
		{width: 160, height: 90, valid: true},
		{width: 159, height: 90},
		{width: 160, height: 0},
		{width: 160, height: stashPHashMaxHeight + 1},
		{width: 160, height: stashPHashMaxPixels/160 + 1},
	} {
		if actual := validStashPHashFrameDimensions(item.width, item.height); actual != item.valid {
			t.Fatalf("dimensions %dx%d valid=%t, want %t", item.width, item.height, actual, item.valid)
		}
	}
}

// stashCompatibilityGolden is the Stash pHash of the lossless 320x180 ffv1
// testsrc2 fixture on this architecture. FFmpeg's scaling is not bit-exact
// across CPU architectures (see internal/stashparity), so each has its own:
// arm64 from stashapp/stash's pkg/hash/videophash, amd64 measured on a
// linux/amd64 host (FFmpeg 8.1.2) by the older and the current builds alike.
func stashCompatibilityGolden(t *testing.T) uint64 {
	t.Helper()
	golden, ok := map[string]uint64{"arm64": 0x826dd572ad40ef2a, "amd64": 0x826fd532ad40ef2a}[runtime.GOARCH]
	if !ok {
		t.Fatalf("no Stash pHash compatibility golden for %s", runtime.GOARCH)
	}
	return golden
}

func TestStashPHashCompatibilityFixture(t *testing.T) {
	// A pHash golden fails, never skips, without FFmpeg. CI pins the packaged
	// release build through VELVET_FFMPEG_PATH.
	ffmpegName := strings.TrimSpace(os.Getenv("VELVET_FFMPEG_PATH"))
	if ffmpegName == "" {
		ffmpegName = "ffmpeg"
	}
	ffmpegPath, err := exec.LookPath(ffmpegName)
	if err != nil {
		t.Fatalf("the Stash pHash compatibility fixture requires ffmpeg (set VELVET_FFMPEG_PATH or put it on PATH): %v", err)
	}
	videoPath := filepath.Join(t.TempDir(), "stash-phash-fixture.mkv")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc2=size=320x180:rate=30", "-t", "10", "-c:v", "ffv1", "-pix_fmt", "yuv420p", "-y", videoPath)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate lossless Stash pHash fixture: %v (%s)", err, strings.TrimSpace(string(output)))
	}

	ffprobePath, err := exec.LookPath(firstNonEmpty(strings.TrimSpace(os.Getenv("VELVET_FFPROBE_PATH")), "ffprobe"))
	if err != nil {
		t.Fatalf("the Stash pHash compatibility fixture requires ffprobe: %v", err)
	}
	source, err := probeStashPHashSource(context.Background(), ffprobePath, videoPath)
	if err != nil || source.duration != 10 {
		t.Fatalf("Stash pHash source = %#v, %v; want a 10 s duration", source, err)
	}
	actual, err := (ffmpegGenerator{path: ffmpegPath}).sampleStashVideoPHash(context.Background(), videoPath, source)
	if err != nil {
		t.Fatalf("compute Stash-compatible pHash: %v", err)
	}
	if golden := stashCompatibilityGolden(t); actual != golden {
		t.Fatalf("pHash = %016x, want the %s golden %016x", actual, runtime.GOARCH, golden)
	}
}

func (repository *generatedAssetRepositoryStub) FailGeneratedAsset(_ context.Context, _, _, code, message string) error {
	repository.failed = true
	repository.failedAssetCode = code
	repository.failedAssetMessage = message
	// As storage does, count starved attempts in a row for the next claim.
	if code == storage.FingerprintFallbackStarved {
		repository.work.FallbackStarvations++
	} else {
		repository.work.FallbackStarvations = 0
	}
	return nil
}
func (repository *generatedAssetRepositoryStub) CancelGeneratedAsset(context.Context, string, string) error {
	repository.cancelled = true
	return nil
}

type generatedAssetGeneratorStub struct {
	err            error
	payload        []byte
	raw            bool
	wantInput      []byte
	wantOutputRoot string
	mutateInput    bool
	minimumTimeout time.Duration
}

type deadlineBlockingGenerator struct{}

func (deadlineBlockingGenerator) Generate(ctx context.Context, _, _ string, _ GenerateThumbnailParams) error {
	<-ctx.Done()
	return ctx.Err()
}

func writeClipProbe(t *testing.T, duration string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffprobe")
	payload := "#!/bin/sh\nprintf '%s' '{\"streams\":[{\"codec_type\":\"video\",\"width\":640,\"height\":360}],\"format\":{\"duration\":\"" + duration + "\"}}'\n"
	if err := os.WriteFile(path, []byte(payload), 0o700); err != nil {
		t.Fatalf("write clip probe: %v", err)
	}
	return path
}

func (generator generatedAssetGeneratorStub) Generate(ctx context.Context, input, output string, _ GenerateThumbnailParams) error {
	if generator.err != nil {
		return generator.err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if generator.minimumTimeout > 0 {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < generator.minimumTimeout {
			return fmt.Errorf("generated asset deadline is too short: %v", time.Until(deadline))
		}
	}
	if generator.wantOutputRoot != "" {
		relative, err := filepath.Rel(generator.wantOutputRoot, output)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return errors.New("generated output was not staged under the runtime root")
		}
	}
	if generator.wantInput != nil {
		contents, err := os.ReadFile(input)
		if err != nil || !bytes.Equal(contents, generator.wantInput) {
			return errors.New("generated asset input did not match the archive member")
		}
	}
	if generator.mutateInput {
		if err := os.WriteFile(input, []byte("changed while generating"), 0o600); err != nil {
			return err
		}
	}
	if generator.raw {
		return os.WriteFile(output, generator.payload, 0o600)
	}
	file, err := os.Create(output)
	if err != nil {
		return err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 2, 2))
	canvas.Set(0, 0, color.White)
	err = jpeg.Encode(file, canvas, &jpeg.Options{Quality: 80})
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// A claim refused because the asset's source is
// disabled is a wait, not a generation failure: source_disabled, never
// retried, nothing run or recorded as an attempt.
func TestAClaimOnADisabledSourceIsSourceDisabled(t *testing.T) {
	repository := &generatedAssetRepositoryStub{claimErr: storage.ErrGeneratedAssetSourceDisabled}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
		Timeout: time.Second}, generatedAssetGeneratorStub{})
	_, err := service.Run(context.Background(), "asset-waiting", "job-waiting")
	var failure *RunError
	if !errors.As(err, &failure) || failure.Code != "source_disabled" || failure.Retryable || IsRetryable(err) {
		t.Fatalf("run on a disabled source = %#v (%v); want a non-retryable source_disabled", failure, err)
	}
	if repository.failed || repository.completed || len(repository.executors) != 0 || repository.failedAttempts != 0 {
		t.Fatalf("a refused claim ran or recorded something: %+v", repository)
	}
}

// A claim that found no usable copy
// anywhere has recorded a wait (no_readable_copy), which is not retried at
// once (the sweep resumes it); one whose locks timed out is a deferral;
// neither runs anything or records an attempt.
func TestClaimsWithoutACopyOrTheirLocksAreRetriedOrDeferred(t *testing.T) {
	for _, test := range []struct {
		err                 error
		code                string
		retryable, deferred bool
	}{{storage.ErrGeneratedAssetNoReadableCopy, "no_readable_copy", false, false},
		{storage.ErrGeneratedAssetClaimDeferred, "claim_deferred", true, true}} {
		repository := &generatedAssetRepositoryStub{claimErr: test.err}
		service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
			Timeout: time.Second}, generatedAssetGeneratorStub{})
		_, err := service.Run(context.Background(), "asset", "job")
		var failure *RunError
		if !errors.As(err, &failure) || failure.Code != test.code || IsRetryable(err) != test.retryable ||
			failure.Deferred != test.deferred {
			t.Fatalf("run after %v = %#v (%v); want %s, retryable %v, deferred %v", test.err, failure, err,
				test.code, test.retryable, test.deferred)
		}
		if repository.failed || repository.completed || len(repository.executors) != 0 {
			t.Fatalf("a refused claim ran or recorded something: %+v", repository)
		}
	}
}

func TestServiceDoesNotPublishOutputWhenCatalogedSourceChangesDuringGeneration(t *testing.T) {
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	input := filepath.Join(sourceRoot, "source.mp4")
	original := []byte("cataloged source")
	if err := os.WriteFile(input, original, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(original)
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "asset-mutated", Type: "thumbnail",
			Parameters: []byte(`{"width":2,"height":2}`)},
		Locations:    []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey:   "asset-mutated.jpg",
		SourceSHA256: hex.EncodeToString(digest[:]),
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		Timeout: time.Second}, generatedAssetGeneratorStub{mutateInput: true})
	if _, err := service.Run(context.Background(), "asset-mutated", "job-mutated"); err == nil {
		t.Fatal("mutated source unexpectedly produced a ready asset")
	}
	if repository.completed || !repository.failed {
		t.Fatalf("mutated source publication state was unsafe: completed=%v failed=%v", repository.completed, repository.failed)
	}
}

func TestServicePersistsGeneratedStashPHashAsTypedBlobEvidence(t *testing.T) {
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	input := filepath.Join(sourceRoot, "source.mp4")
	contents := []byte("stable cataloged source")
	if err := os.WriteFile(input, contents, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(contents)
	payload, err := json.Marshal(perceptualFingerprintDocument{Version: perceptualFingerprintVersion,
		StashVideo: stashVideoFingerprintDocument{
			Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: storage.FingerprintPHashVersion,
			Value: "fedcba9876543210", DurationMS: 60_000,
		}})
	if err != nil {
		t.Fatalf("encode fingerprint fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", BlobID: "blob-1",
			Type: string(storage.SeekAssetFingerprint), GeneratorVersion: perceptualFingerprintVersion,
			Parameters: []byte(`{"durationMs":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: hex.EncodeToString(digest[:]),
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		Timeout: time.Second}, generatedAssetGeneratorStub{raw: true, payload: payload})
	if _, err := service.Run(context.Background(), "fingerprint-asset", "job-1"); err != nil {
		t.Fatalf("run fingerprint job: %v", err)
	}
	if !repository.completed || len(repository.fingerprints) != 1 ||
		repository.fingerprints[0].Algorithm != storage.FingerprintStashVideoPHash ||
		repository.fingerprints[0].AlgorithmVersion != storage.FingerprintPHashVersion ||
		repository.fingerprints[0].Value != "fedcba9876543210" {
		t.Fatalf("generated pHash was not persisted as typed evidence: %#v", repository.fingerprints)
	}
}

func TestFingerprintGenerationUsesDedicatedTimeout(t *testing.T) {
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	input := filepath.Join(sourceRoot, "source.mp4")
	contents := []byte("fingerprint timeout source")
	if err := os.WriteFile(input, contents, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(contents)
	payload, err := json.Marshal(perceptualFingerprintDocument{Version: perceptualFingerprintVersion,
		StashVideo: stashVideoFingerprintDocument{
			Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: storage.FingerprintPHashVersion,
			Value: "fedcba9876543210", DurationMS: 60_000}})
	if err != nil {
		t.Fatalf("encode fingerprint fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-timeout", BlobID: "blob-1",
			Type: string(storage.SeekAssetFingerprint), GeneratorVersion: perceptualFingerprintVersion,
			Parameters: []byte(`{"durationMs":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "fingerprint-timeout.json", SourceSHA256: hex.EncodeToString(digest[:])}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		Timeout: 10 * time.Millisecond, FingerprintTimeout: time.Second},
		generatedAssetGeneratorStub{raw: true, payload: payload, minimumTimeout: 500 * time.Millisecond})
	if _, err := service.Run(context.Background(), "fingerprint-timeout", "job-1"); err != nil {
		t.Fatalf("fingerprint did not receive its dedicated timeout: %v", err)
	}
}

func TestPreviewGenerationUsesDedicatedTimeout(t *testing.T) {
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	input := filepath.Join(sourceRoot, "source.mp4")
	contents := []byte("preview timeout source")
	if err := os.WriteFile(input, contents, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(contents)
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "preview-timeout", BlobID: "blob-1",
			Type: string(storage.SeekAssetPreview), Parameters: []byte(`{"width":640,"height":360,"startMs":0,"durationMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "preview-timeout.mp4", SourceSHA256: hex.EncodeToString(digest[:])}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		FFprobePath: writeClipProbe(t, "10.000"), Timeout: 10 * time.Millisecond, SeekTimeout: time.Second},
		generatedAssetGeneratorStub{minimumTimeout: 200 * time.Millisecond})
	if _, err := service.Run(context.Background(), "preview-timeout", "job-1"); err != nil {
		t.Fatalf("preview did not receive its dedicated timeout: %v", err)
	}
}

func TestFingerprintTimeoutCancelsGenerationAndPersistsFailure(t *testing.T) {
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	input := filepath.Join(sourceRoot, "source.mp4")
	contents := []byte("fingerprint cancellation source")
	if err := os.WriteFile(input, contents, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(contents)
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-cancel", BlobID: "blob-1",
			Type: string(storage.SeekAssetFingerprint), GeneratorVersion: perceptualFingerprintVersion,
			Parameters: []byte(`{"durationMs":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "fingerprint-cancel.json", SourceSHA256: hex.EncodeToString(digest[:])}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		Timeout: time.Second, FingerprintTimeout: 20 * time.Millisecond}, deadlineBlockingGenerator{})
	started := time.Now()
	if _, err := service.Run(context.Background(), "fingerprint-cancel", "job-1"); err == nil {
		t.Fatal("timed out fingerprint generation unexpectedly succeeded")
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("fingerprint timeout did not cancel generation promptly: %v", elapsed)
	}
	if !repository.failed || repository.completed {
		t.Fatalf("timed out fingerprint did not persist a retryable failure: failed=%v completed=%v",
			repository.failed, repository.completed)
	}
}

func TestSeekOutputValidationRejectsTruncatedSpriteAndManifest(t *testing.T) {
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 2, Height: 2,
		DurationMS: 4_000, IntervalMS: 1_000, Columns: 2, Rows: 2, SpriteAssetID: "sprite-id"}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 4, 4)), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode sprite fixture: %v", err)
	}
	spriteBytes := encoded.Bytes()
	scanStart := bytes.Index(spriteBytes, []byte{0xff, 0xda})
	if scanStart < 0 {
		t.Fatal("sprite fixture has no scan data")
	}
	spritePath := filepath.Join(t.TempDir(), "truncated.jpg")
	if err := os.WriteFile(spritePath, spriteBytes[:min(len(spriteBytes), scanStart+12)], 0o600); err != nil {
		t.Fatalf("write truncated sprite: %v", err)
	}
	if err := validateSprite(spritePath, params); err == nil {
		t.Fatal("truncated sprite passed full validation")
	}

	vttPath := filepath.Join(t.TempDir(), "truncated.vtt")
	manifest, err := renderVTT(params)
	if err != nil {
		t.Fatalf("render VTT fixture: %v", err)
	}
	if err := os.WriteFile(vttPath, []byte(manifest[:len(manifest)/2]), 0o600); err != nil {
		t.Fatalf("write truncated VTT: %v", err)
	}
	if err := validateVTT(vttPath, params); err == nil {
		t.Fatal("truncated VTT passed exact cue validation")
	}
}

func TestServiceStagesOutputOutsidePersistentGeneratedRoot(t *testing.T) {
	generatedRoot := t.TempDir()
	runtimeRoot := t.TempDir()
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:      storage.GeneratedAsset{ID: "asset-runtime", Type: "thumbnail", Parameters: []byte(`{"width":2,"height":2}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: t.TempDir(), RelativePath: "source.jpg"}},
		StorageKey: "asset-runtime.jpg",
	}}
	input := filepath.Join(repository.work.Locations[0].SourceRoot, "source.jpg")
	if err := os.WriteFile(input, []byte("source"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot, Timeout: time.Second},
		generatedAssetGeneratorStub{wantOutputRoot: runtimeRoot})
	if _, err := service.Run(context.Background(), "asset-runtime", "job-runtime"); err != nil {
		t.Fatalf("generate with isolated runtime root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(generatedRoot, "asset-runtime.jpg")); err != nil {
		t.Fatalf("published generated media is missing: %v", err)
	}
	entries, err := os.ReadDir(generatedRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("generated root retained finalization files: %v, %#v", err, entries)
	}
}

func TestServiceStagesZIPMemberForGeneratedAsset(t *testing.T) {
	mediaRoot := t.TempDir()
	archivePath := filepath.Join(mediaRoot, "gallery.zip")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("create archive: %v", err)
	}
	writer := zip.NewWriter(archive)
	member, err := writer.Create("pages/001.jpg")
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	payload := []byte("archive-image-bytes")
	if _, err := member.Write(payload); err != nil {
		t.Fatalf("write member: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close archive writer: %v", err)
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("close archive: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "asset-zip",
			Parameters: []byte(`{"width":640,"height":360,"timestampMs":0}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "gallery.zip",
			ArchiveMemberPath: "pages/001.jpg"}}, StorageKey: "asset-zip.jpg",
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir()},
		generatedAssetGeneratorStub{wantInput: payload})
	if _, err := service.Run(context.Background(), "asset-zip", "job-zip"); err != nil || !repository.completed {
		t.Fatalf("generate from archive member: %#v, %v", repository, err)
	}
}

func TestServiceGeneratesAndChecksumsThumbnailWithSoftwareFallback(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir()}, generatedAssetGeneratorStub{payload: []byte("jpeg fixture")})
	asset, err := service.Run(context.Background(), "asset-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) || !repository.completed || repository.failed || repository.cancelled {
		t.Fatalf("generate thumbnail: %#v, %#v, %v", asset, repository, err)
	}
	if repository.completedStorageKey != "asset-1.jpg" || len(repository.completedChecksum) != 64 || repository.completedSize <= 0 {
		t.Fatalf("unexpected completion identity: %#v", repository)
	}
}

func TestServiceGeneratesAndValidatesClipWithSoftwareExecutor(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "image.jpg"), []byte("image"), 0o600); err != nil {
		t.Fatalf("write clip source fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "clip-1", Type: "clip",
			Parameters: []byte(`{"width":640,"height":360,"startMs":0,"durationMs":2000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "image.jpg"}},
		StorageKey: "clip-1.mp4",
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), FFprobePath: writeClipProbe(t, "2.000")},
		generatedAssetGeneratorStub{payload: []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, raw: true})
	asset, err := service.Run(context.Background(), "clip-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) || !repository.completed ||
		len(repository.executors) != 1 || repository.executors[0] != "software" ||
		repository.completedStorageKey != "clip-1.mp4" {
		t.Fatalf("generate clip: %#v, %#v, %v", asset, repository, err)
	}
}

func TestServiceRejectsClipWithWrongDuration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("not trusted without a probe"), 0o600); err != nil {
		t.Fatalf("write clip fixture: %v", err)
	}
	err := validateClip(context.Background(), path,
		GenerateThumbnailParams{Width: 640, Height: 360, DurationMS: 2000}, writeClipProbe(t, "0.040"))
	if err == nil {
		t.Fatal("expected wrong-duration clip to be rejected")
	}
}

func TestServiceRejectsCorruptThumbnailWithoutFallbackOrRetry(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	planner := staticPlanner{executors: []PlannedExecutor{
		{Name: "nvidia", Generator: generatedAssetGeneratorStub{payload: []byte("not a jpeg"), raw: true}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("valid fallback")}},
	}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
	_, err := service.Run(context.Background(), "asset-1", "job-1")
	if !errors.Is(err, ErrInvalidOutput) || IsRetryable(err) || !repository.failed || repository.completed ||
		len(repository.executors) != 1 || repository.executors[0] != "nvidia" {
		t.Fatalf("corrupt output was not terminal: %#v, %v", repository, err)
	}
}

func TestServicePersistsActionableDecodeFailure(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", Type: "perceptual_fingerprint", GeneratorVersion: perceptualFingerprintVersion,
			Parameters: []byte(`{"durationMS":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: mediaSHA256,
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir()},
		generatedAssetGeneratorStub{err: errors.New("Invalid data found when processing input")})

	// The source stays readable and the decode fails again: the content is
	// proven undecodable, which is terminal.
	_, err := service.Run(context.Background(), "fingerprint-asset", "job-1")
	var runErr *RunError
	if !errors.As(err, &runErr) || runErr.Code != "media_undecodable" || runErr.Retryable ||
		repository.failedAttemptCode != "media_undecodable" || repository.failedAssetCode != "media_undecodable" {
		t.Fatalf("decode failure was not classified: repository=%#v err=%v", repository, err)
	}
}

// flakyDecodeGenerator fails its first decode as if it read a short file and
// then writes its payload.
// mediaSHA256 is the SHA-256 of the five-byte "media" source the service
// tests catalog.
const mediaSHA256 = "721c9525ade2ea8903d343ef25cf68b9bf4ab0aad56bb7b01fbe48d09bc7fcf4"

type flakyDecodeGenerator struct {
	calls   *int
	payload []byte
	// failures is how many decodes fail before one succeeds; zero is one.
	failures int
}

func (generator flakyDecodeGenerator) Generate(_ context.Context, _, output string, _ GenerateThumbnailParams) error {
	*generator.calls++
	if *generator.calls <= max(1, generator.failures) {
		return errors.New("moov atom not found")
	}
	return os.WriteFile(output, generator.payload, 0o600)
}

func TestServiceRetriesADecodeFailureThatDoesNotRepeat(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", BlobID: "blob-1", Type: "perceptual_fingerprint",
			GeneratorVersion: perceptualFingerprintVersion, Parameters: []byte(`{"durationMS":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: mediaSHA256,
	}}
	payload, _ := json.Marshal(perceptualFingerprintDocument{Version: perceptualFingerprintVersion,
		StashVideo: stashVideoFingerprintDocument{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: storage.FingerprintPHashVersion, Value: "0123456789abcdef", DurationMS: 60_000}})
	calls := 0
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir()},
		flakyDecodeGenerator{calls: &calls, payload: payload})
	if _, err := service.Run(context.Background(), "fingerprint-asset", "job-1"); err != nil || calls != 2 ||
		!repository.completed || repository.failedAssetCode != "" {
		t.Fatalf("a decode failure that did not repeat: err=%v calls=%d repository=%#v", err, calls, repository)
	}
}

func TestServiceFallsBackWhenHardwareTranscodeOutputFailsValidation(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	plan := transcode.Plan{Intent: transcode.IntentTranscode,
		Video: transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
		Audio: transcode.Stream{Action: transcode.ActionOmit}, Subtitle: transcode.Stream{Action: transcode.ActionOmit}}
	parameters, err := json.Marshal(map[string]any{"width": 640, "height": 360, "durationMS": 60_000,
		"streamPlan": plan})
	if err != nil {
		t.Fatalf("encode transcode parameters: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:      storage.GeneratedAsset{ID: "asset-transcode", Type: "transcoded_rendition", Parameters: parameters},
		Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
		StorageKey: "asset-transcode.mp4",
	}}
	probePath := filepath.Join(t.TempDir(), "ffprobe")
	probeScript := "#!/bin/sh\nfor last do :; done\nif grep -q bad \"$last\"; then codec=hevc; else codec=h264; fi\nprintf '{\"streams\":[{\"codec_type\":\"video\",\"codec_name\":\"%s\",\"width\":640,\"height\":360}],\"format\":{\"format_name\":\"mp4\",\"duration\":\"60.0\"}}' \"$codec\"\n"
	if err := os.WriteFile(probePath, []byte(probeScript), 0o700); err != nil {
		t.Fatalf("write validation probe: %v", err)
	}
	planner := staticPlanner{executors: []PlannedExecutor{
		{Name: "nvidia", Generator: generatedAssetGeneratorStub{payload: []byte("bad hardware output"), raw: true}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("good software output"), raw: true}},
	}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir(), FFprobePath: probePath,
		TranscodeTimeout: time.Minute}, planner)
	if _, err := service.Run(context.Background(), "asset-transcode", "job-transcode"); err != nil {
		t.Fatalf("hardware validation fallback failed: %v", err)
	}
	if !repository.completed || repository.failed || len(repository.executors) != 2 ||
		repository.executors[0] != "nvidia" || repository.executors[1] != "software" {
		t.Fatalf("invalid hardware output did not fall back exactly once: %#v", repository)
	}
}

func TestServicePersistsCancellationWithoutRecordingFailure(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service := NewWithGenerator(repository, Config{PersistentRoot: t.TempDir()}, generatedAssetGeneratorStub{err: context.Canceled})
	_, err := service.Run(ctx, "asset-1", "job-1")
	if !errors.Is(err, context.Canceled) || !repository.cancelled || repository.failed || repository.completed {
		t.Fatalf("cancellation was not preserved: %#v, %v", repository, err)
	}
}

func TestServiceRecordsHardwareFailureBeforeSoftwareFallback(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	planner := staticPlanner{executors: []PlannedExecutor{
		{Name: "nvidia", Generator: generatedAssetGeneratorStub{err: errors.New("hardware failed")}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg fallback")}},
	}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
	asset, err := service.Run(context.Background(), "asset-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) || !repository.completed {
		t.Fatalf("software fallback did not complete: %#v, %#v, %v", asset, repository, err)
	}
	if len(repository.executors) != 2 || repository.executors[0] != "nvidia" || repository.executors[1] != "software" ||
		repository.failedAttempts != 1 {
		t.Fatalf("executor attempt history was not preserved: %#v", repository)
	}
}

func TestCapabilityDetectionDoesNotAdvertiseUnpackagedHardware(t *testing.T) {
	planner := newFFmpegPlanner(filepath.Join(t.TempDir(), "missing-ffmpeg"), "")
	capabilities, err := planner.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("inspect unavailable FFmpeg: %v", err)
	}
	if len(capabilities) != 7 || capabilities[0].Packaged {
		t.Fatalf("unavailable software capability was overstated: %#v", capabilities)
	}
	for _, capability := range capabilities[1:] {
		if capability.Packaged || capability.Visible || capability.Usable || capability.Healthy || capability.Eligible {
			t.Fatalf("unavailable hardware capability was overstated: %#v", capability)
		}
	}
}

func TestCapabilityDetectionPropagatesCancellationWithoutCachingIt(t *testing.T) {
	planner := newFFmpegPlanner(filepath.Join(t.TempDir(), "missing-ffmpeg"), "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := planner.Capabilities(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("capability cancellation was not propagated: %v", err)
	}
	capabilities, err := planner.Capabilities(context.Background())
	if err != nil || len(capabilities) != 7 {
		t.Fatalf("cancelled detection poisoned later inspection: %#v, %v", capabilities, err)
	}
}

func TestCapabilityTTLRefreshClearsPublishedTupleSnapshot(t *testing.T) {
	planner := newFFmpegPlanner(filepath.Join(t.TempDir(), "missing-ffmpeg"), "")
	planner.detected = true
	planner.detectedAt = time.Now().Add(-capabilityCacheTTL - time.Second)
	planner.base = []Capability{readyCapability("software")}
	key := capabilityKey("nvidia", "gpu-old", strings.Repeat("b", 64))
	planner.known[key] = Capability{Key: key, DeviceID: "gpu-old", TupleDigest: strings.Repeat("b", 64),
		Backend: "nvidia", Operation: "thumbnail", Packaged: true, Visible: true, Usable: true, Healthy: true, Eligible: true}
	planner.knownAt[key] = time.Now().Add(-capabilityCacheTTL)
	capabilities, err := planner.Capabilities(context.Background())
	if err != nil || len(capabilities) != 7 || len(planner.known) != 0 {
		t.Fatalf("expired capability snapshot remained published: %#v, known=%#v, err=%v", capabilities, planner.known, err)
	}
}

func TestCapabilityTTLRefreshPreservesActiveQuarantineForSameRuntime(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	planner := newFFmpegPlanner(ffmpegPath, "")
	if _, err := planner.baseCapabilities(context.Background()); err != nil {
		t.Fatalf("detect capabilities: %v", err)
	}
	key := capabilityKey("nvidia", "gpu-test", strings.Repeat("c", 64))
	planner.RecordResult(key, false)
	planner.RecordResult(key, false)
	planner.RecordResult(key, false)
	planner.mu.Lock()
	wantQuarantine := planner.health[key].quarantinedUntil
	planner.detectedAt = time.Now().Add(-capabilityCacheTTL - time.Second)
	planner.mu.Unlock()
	if _, err := planner.Capabilities(context.Background()); err != nil {
		t.Fatalf("refresh capabilities: %v", err)
	}
	planner.mu.RLock()
	gotQuarantine := planner.health[key].quarantinedUntil
	planner.mu.RUnlock()
	if !gotQuarantine.Equal(wantQuarantine) || !gotQuarantine.After(time.Now()) {
		t.Fatalf("same-runtime refresh erased quarantine: got %v, want %v", gotQuarantine, wantQuarantine)
	}
}

func TestVisibleCapabilityStageDoesNotClaimOperationUsability(t *testing.T) {
	capability := Capability{Backend: "nvidia", Operation: "thumbnail", Packaged: true}
	applyVisibleDevice(&capability, hardwareDevice{id: "nvidia-stable"})
	if !capability.Visible || capability.DeviceID != "nvidia-stable" {
		t.Fatalf("accessible device was not marked visible: %#v", capability)
	}
	if capability.Usable || capability.Healthy || capability.Eligible {
		t.Fatalf("device visibility incorrectly implied operation readiness: %#v", capability)
	}
}

func TestHardwareIdentityRejectsOrdinalFallbacks(t *testing.T) {
	if identity, stable := stableDeviceIdentity("nvidia", "/dev/nvidia999999"); stable || identity != "" {
		t.Fatalf("missing NVIDIA UUID/PCI identity used ordinal fallback: %q", identity)
	}
	if identity, stable := stableDeviceIdentity("vaapi", filepath.Join(t.TempDir(), "renderD128")); stable || identity != "" {
		t.Fatalf("missing DRM sysfs identity used render-node fallback: %q", identity)
	}
}

func TestHardwareSelectionSkipsAccessibleSelectorWithoutStableIdentity(t *testing.T) {
	device, selected := selectHardwareDeviceFromSelectors(
		hardwareCandidate{backend: "videotoolbox", hwaccel: "videotoolbox"},
		[]string{"unstable-logical-device", "system-videotoolbox"},
	)
	if !selected || device.selector != "system-videotoolbox" {
		t.Fatalf("later stable device was not selected: %#v, selected=%v", device, selected)
	}
}

func TestCapabilityRefreshPrunesUnavailableDeviceButRetainsItsHealth(t *testing.T) {
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	key := capabilityKey("nvidia", "removed-gpu", strings.Repeat("d", 64))
	planner.known[key] = Capability{Key: key, DeviceID: "removed-gpu", Backend: "nvidia", Visible: true, Usable: true,
		Healthy: true, Eligible: true}
	planner.knownAt[key] = time.Now()
	planner.health[key] = capabilityHealth{quarantinedUntil: time.Now().Add(capabilityQuarantine)}
	planner.pruneUnavailableKnownCapabilitiesLocked()
	if _, exists := planner.known[key]; exists {
		t.Fatal("unavailable device capability remained published")
	}
	if !planner.health[key].quarantinedUntil.After(time.Now()) {
		t.Fatal("device disappearance erased exact-key quarantine history")
	}
}

func TestRuntimeHardwareFailuresDegradeAndQuarantineCapability(t *testing.T) {
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	key := capabilityKey("nvidia", "gpu-0", strings.Repeat("a", 64))
	nvidia := readyCapability("nvidia")
	nvidia.Key, nvidia.DeviceID, nvidia.TupleDigest = key, "gpu-0", strings.Repeat("a", 64)
	planner.known[key] = nvidia
	planner.knownAt[key] = time.Now()
	planner.RecordResult(key, false)
	if planner.known[key].Healthy || planner.known[key].Eligible || planner.known[key].ReasonCodes[0] != "execution_failed" {
		t.Fatalf("first hardware failure was not attributed: %#v", planner.known[key])
	}
	planner.RecordResult(key, false)
	if planner.known[key].ReasonCodes[0] != "degraded" {
		t.Fatalf("second hardware failure did not degrade capability: %#v", planner.known[key])
	}
	planner.RecordResult(key, false)
	if planner.known[key].ReasonCodes[0] != "quarantined" || !planner.health[key].quarantinedUntil.After(time.Now()) {
		t.Fatalf("third hardware failure did not quarantine capability: %#v", planner.known[key])
	}
	planner.RecordResult(key, true)
	if planner.known[key].Healthy || len(planner.health[key].failures) != 3 {
		t.Fatalf("interleaved success incorrectly erased rolling health: %#v", planner.known[key])
	}
}

func TestLivePlaybackFailuresDoNotQuarantineGeneratedAssetCapabilities(t *testing.T) {
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	baseKey := capabilityKeyForOperation("nvidia", "gpu-0", "transcode", strings.Repeat("b", 64))
	nvidia := readyCapability("nvidia")
	nvidia.Key, nvidia.DeviceID, nvidia.TupleDigest = baseKey, "gpu-0", strings.Repeat("b", 64)
	planner.known[baseKey] = nvidia
	planner.knownAt[baseKey] = time.Now()
	planner.RecordResult(baseKey+":live-hls:"+strings.Repeat("1", 64), false)
	planner.RecordResult(baseKey+":live-hls:"+strings.Repeat("2", 64), false)
	if len(planner.health[baseKey].failures) != 0 || !planner.known[baseKey].Healthy || !planner.known[baseKey].Eligible {
		t.Fatalf("live playback failures wrote generated asset health: health=%#v capability=%#v",
			planner.health[baseKey], planner.known[baseKey])
	}
	if _, polluted := planner.knownAt[baseKey+":live-hls:"+strings.Repeat("2", 64)]; polluted {
		t.Fatal("exact live health polluted the published capability index")
	}
}

func TestCapabilityEvictionBoundsCompanionHealthIndex(t *testing.T) {
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	now := time.Now()
	for index := 0; index < 150; index++ {
		digest := fmt.Sprintf("%064x", index+1)
		key := capabilityKeyForOperation("nvidia", fmt.Sprintf("gpu-%d", index), "transcode", digest)
		capability := readyCapability("nvidia")
		capability.Key, capability.DeviceID, capability.TupleDigest = key, fmt.Sprintf("gpu-%d", index), digest
		planner.rememberCapabilities([]Capability{capability}, now.Add(time.Duration(index)*time.Second))
		planner.RecordResult(key, false)
	}
	if len(planner.known) > 100 || len(planner.knownAt) > 100 || len(planner.healthAt) > 100 {
		t.Fatalf("capability state escaped its bound: known=%d knownAt=%d healthAt=%d",
			len(planner.known), len(planner.knownAt), len(planner.healthAt))
	}
}

func TestSpriteGenerationTimeoutGrowsWithTileCount(t *testing.T) {
	if got := spriteGenerationTimeout(4*time.Minute, 2, 2); got != 4*time.Minute {
		t.Fatalf("small sprite timeout = %s", got)
	}
	if got := spriteGenerationTimeout(4*time.Minute, 20, 20); got != 800*time.Second {
		t.Fatalf("large sprite timeout = %s, want 13m20s", got)
	}
	if got := spriteGenerationTimeout(4*time.Minute, 30, 20); got != 15*time.Minute {
		t.Fatalf("capped sprite timeout = %s, want 15m", got)
	}
}

type sensingPlanner struct {
	staticPlanner
	capability  Capability
	found       bool
	quarantined map[string]bool
}

func (planner sensingPlanner) SensedPlaybackEncoder(context.Context) (Capability, bool, error) {
	return planner.capability, planner.found, nil
}

func (planner sensingPlanner) ExecutionQuarantined(key string) bool {
	return planner.quarantined[key]
}

func TestSpritePlanUsesVAAPIDecodeBeforeSoftware(t *testing.T) {
	service := &Service{
		config: Config{FFmpegPath: "/opt/velvet-media/bin/ffmpeg"},
		clip:   ffmpegGenerator{path: "/opt/velvet-media/bin/ffmpeg"},
		planner: sensingPlanner{capability: Capability{
			Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128",
		}, found: true},
	}
	plan := service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite))
	if len(plan.Executors) != 2 || plan.Executors[0].Name != "vaapi" || plan.Executors[1].Name != "software" {
		t.Fatalf("sprite plan = %#v", plan.Executors)
	}
	hardware, ok := plan.Executors[0].Generator.(ffmpegGenerator)
	if !ok || hardware.hwaccel != "vaapi" || hardware.device != "/dev/dri/renderD128" {
		t.Fatalf("hardware sprite generator = %#v", plan.Executors[0].Generator)
	}
	arguments := strings.Join(spriteFrameArgs(hardware, "scene.mp4", "frame-0001.jpg", 10, GenerateThumbnailParams{
		Width: 160, Height: 90, IntervalMS: 10_000, Columns: 20, Rows: 20,
	}), " ")
	if !strings.Contains(arguments, "-threads 1 -hwaccel vaapi -hwaccel_device /dev/dri/renderD128 -hwaccel_output_format vaapi -skip_frame nokey -ss 10.000") ||
		!strings.Contains(arguments, "scale_vaapi=w=160:h=90:force_original_aspect_ratio=decrease:force_divisible_by=2:format=nv12,hwdownload,format=nv12,pad=160:90") ||
		!strings.Contains(arguments, "-frames:v 1") || strings.Contains(arguments, "fps=") || strings.Contains(arguments, "libx264") {
		t.Fatalf("sprite extract arguments = %s", arguments)
	}
	software := strings.Join(spriteFrameArgs(ffmpegGenerator{path: "ffmpeg"}, "scene.mp4", "frame-0001.jpg", 10, GenerateThumbnailParams{
		Width: 160, Height: 90, IntervalMS: 10_000, Columns: 20, Rows: 20,
	}), " ")
	if !strings.Contains(software, "-threads 4 -skip_frame nokey -ss 10.000 -i scene.mp4") ||
		!strings.Contains(software, "-vf scale=160:90:force_original_aspect_ratio=decrease,pad=160:90") ||
		strings.Contains(software, "vaapi") {
		t.Fatalf("software sprite extract arguments = %s", software)
	}
}

func TestSpritePlanSkipsQuarantinedVAAPI(t *testing.T) {
	service := &Service{
		clip: ffmpegGenerator{path: "ffmpeg"},
		planner: sensingPlanner{
			capability:  Capability{Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128"},
			found:       true,
			quarantined: map[string]bool{"vaapi:vaapi-abc:sprite:ffmpeg": true},
		},
	}
	plan := service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite))
	if len(plan.Executors) != 1 || plan.Executors[0].Name != "software" {
		t.Fatalf("quarantined sprite plan = %#v", plan.Executors)
	}
}

func TestPreviewPlanDecodesEverySegmentOnVAAPIBeforeSoftware(t *testing.T) {
	service := &Service{
		config: Config{FFmpegPath: "/opt/velvet-media/bin/ffmpeg", FFprobePath: "/opt/velvet-media/bin/ffprobe"},
		clip:   ffmpegGenerator{path: "/opt/velvet-media/bin/ffmpeg"},
		planner: sensingPlanner{capability: Capability{
			Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128",
		}, found: true},
	}
	plan := service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetPreview))
	if len(plan.Executors) != 2 || plan.Executors[0].Name != "vaapi" || plan.Executors[1].Name != "software" ||
		plan.Executors[0].CapabilityKey != "vaapi:vaapi-abc:preview:ffmpeg" ||
		plan.Executors[1].CapabilityKey != "software:default:preview:ffmpeg" {
		t.Fatalf("preview plan = %#v", plan.Executors)
	}
	hardware, ok := plan.Executors[0].Generator.(ffmpegGenerator)
	if !ok || hardware.hwaccel != "vaapi" || hardware.device != "/dev/dri/renderD128" ||
		hardware.probePath != "/opt/velvet-media/bin/ffprobe" {
		t.Fatalf("hardware preview generator = %#v", plan.Executors[0].Generator)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
		SegmentMS: 750, SegmentStarts: []int64{0, 2_000, 4_000}}
	arguments := strings.Join(segmentedPreviewArgs(hardware, "scene.mp4", "preview.mp4", params), " ")
	segment := "-hwaccel vaapi -hwaccel_device /dev/dri/renderD128 -hwaccel_output_format vaapi -noaccurate_seek -ss "
	if strings.Count(arguments, segment) != 3 || strings.Contains(arguments, " -t ") ||
		strings.Count(arguments, "trim=duration=0.750,setpts=PTS-STARTPTS,scale_vaapi=w=320:h=180:force_original_aspect_ratio=decrease:force_divisible_by=2:format=nv12,hwdownload,format=nv12") != 3 ||
		strings.Contains(arguments, "fast_bilinear") || !strings.Contains(arguments, "-c:v libx264 -preset ultrafast") {
		t.Fatalf("hardware preview arguments = %s", arguments)
	}
	software := strings.Join(segmentedPreviewArgs(service.clip.(ffmpegGenerator), "scene.mp4", "preview.mp4", params), " ")
	if strings.Contains(software, "-hwaccel") || strings.Contains(software, "scale_vaapi") ||
		strings.Count(software, "-noaccurate_seek -ss ") != 3 || strings.Count(software, "-i scene.mp4") != 3 ||
		strings.Count(software, "trim=duration=0.750,setpts=PTS-STARTPTS,scale=320:180") != 3 {
		t.Fatalf("software preview arguments = %s", software)
	}
}

func TestVAAPIPreviewSendsUndecodableSourcesToSoftware(t *testing.T) {
	root := t.TempDir()
	probePath := filepath.Join(root, "ffprobe")
	probe := "#!/bin/sh\nprintf 'codec_name=wmv3\\npix_fmt=yuv420p\\nprofile=Main\\nwidth=1920\\nheight=1080\\n'\n"
	if err := os.WriteFile(probePath, []byte(probe), 0o700); err != nil {
		t.Fatalf("write probe: %v", err)
	}
	generator := ffmpegGenerator{path: filepath.Join(root, "missing-ffmpeg"), hwaccel: "vaapi",
		device: "/dev/dri/renderD128", probePath: probePath}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
		SegmentMS: 750, SegmentStarts: []int64{0, 2_000}}
	err := generator.Generate(context.Background(), "scene.wmv", filepath.Join(root, "preview.mp4"), params)
	if !errors.Is(err, errHardwareUnsupported) {
		t.Fatalf("undecodable VAAPI preview error = %v", err)
	}
}

func TestVAAPISpriteFailsInsteadOfBlankingTilesAfterDecodeError(t *testing.T) {
	root := t.TempDir()
	ffmpegPath := filepath.Join(root, "ffmpeg")
	// The first tile decodes everywhere; later tiles fail like a GPU sync
	// error on VAAPI but decode in software.
	script := "#!/bin/sh\nfor last do :; done\ncase \"$*\" in *frame-0000.jpg*|*-hwaccel*) ;; *) printf x > \"$last\"; exit 0;; esac\ncase \"$last\" in *frame-0000.jpg) printf x > \"$last\"; exit 0;; esac\necho 'Failed to sync surface' >&2\nexit 1\n"
	if err := os.WriteFile(ffmpegPath, []byte(script), 0o700); err != nil {
		t.Fatalf("write ffmpeg stub: %v", err)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 32, Height: 18,
		IntervalMS: 1_000, Columns: 2, Rows: 2, DurationMS: 4_000}
	err := (ffmpegGenerator{path: ffmpegPath, hwaccel: "vaapi", device: "/dev/dri/renderD128"}).
		generateSprite(context.Background(), "scene.mp4", filepath.Join(root, "sprite.jpg"), params)
	if err == nil || !strings.Contains(err.Error(), "Failed to sync surface") {
		t.Fatalf("hardware sprite decode error = %v", err)
	}
}

func TestVAAPISpriteBlanksTilesNoDecoderCanWrite(t *testing.T) {
	root := t.TempDir()
	ffmpegPath := filepath.Join(root, "ffmpeg")
	// Only the first tile has a keyframe at or after it, on every decoder;
	// the tile command fails like FFmpeg when no packet reaches the output.
	script := "#!/bin/sh\nfor last do :; done\ncase \"$last\" in *frame-0000.jpg) printf x > \"$last\"; exit 0;; *.jpg) case \"$*\" in *tile=*) printf x > \"$last\"; exit 0;; esac;; esac\necho 'Nothing was written into output file' >&2\nexit 1\n"
	if err := os.WriteFile(ffmpegPath, []byte(script), 0o700); err != nil {
		t.Fatalf("write ffmpeg stub: %v", err)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 32, Height: 18,
		IntervalMS: 1_000, Columns: 2, Rows: 2, DurationMS: 4_000}
	err := (ffmpegGenerator{path: ffmpegPath, hwaccel: "vaapi", device: "/dev/dri/renderD128"}).
		generateSprite(context.Background(), "scene.mp4", filepath.Join(root, "sprite.jpg"), params)
	if err != nil {
		t.Fatalf("tiles no decoder can write failed the hardware sprite: %v", err)
	}
}

func TestVAAPISpriteSendsUndecodableSourcesToSoftware(t *testing.T) {
	root := t.TempDir()
	probePath := filepath.Join(root, "ffprobe")
	probe := "#!/bin/sh\nprintf 'codec_name=av1\\npix_fmt=yuv420p\\nprofile=Main\\nwidth=3840\\nheight=1920\\n'\n"
	if err := os.WriteFile(probePath, []byte(probe), 0o700); err != nil {
		t.Fatalf("write probe: %v", err)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 32, Height: 18,
		IntervalMS: 1_000, Columns: 2, Rows: 2, DurationMS: 4_000}
	err := (ffmpegGenerator{path: filepath.Join(root, "missing-ffmpeg"), hwaccel: "vaapi", probePath: probePath}).
		generateSprite(context.Background(), "scene.mp4", filepath.Join(root, "sprite.jpg"), params)
	if !errors.Is(err, errHardwareUnsupported) {
		t.Fatalf("undecodable VAAPI sprite error = %v", err)
	}
}

func TestFFmpegGeneratorSamplesSpriteWithoutDecodingPastTheVideo(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	root := t.TempDir()
	input := filepath.Join(root, "short.mp4")
	output := filepath.Join(root, "sprite.jpg")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc=size=64x36:rate=1", "-t", "2", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create sprite source: %v: %s", err, combined)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 32, Height: 18,
		IntervalMS: 1_000, Columns: 2, Rows: 2, DurationMS: 400_000}
	started := time.Now()
	if err := (ffmpegGenerator{path: ffmpegPath}).generateSprite(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate sprite: %v", err)
	}
	if time.Since(started) > 20*time.Second {
		t.Fatalf("sprite generation decoded far past a 2s source: %s", time.Since(started))
	}
	if err := validateSprite(output, params); err != nil {
		t.Fatalf("validate sprite: %v", err)
	}
}

func TestFFmpegGeneratorProducesDecodableGoldenThumbnail(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	root := t.TempDir()
	input := filepath.Join(root, "golden.mp4")
	output := filepath.Join(root, "golden.jpg")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc=size=128x72:rate=1", "-t", "1", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create golden video: %v: %s", err, combined)
	}
	params := GenerateThumbnailParams{Width: 64, Height: 36}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate golden thumbnail: %v", err)
	}
	if err := validateThumbnail(output, params); err != nil {
		t.Fatalf("validate golden thumbnail: %v", err)
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("FFprobe is not installed")
	}
	planner := newFFmpegPlanner(ffmpegPath, ffprobePath)
	if _, err := planner.baseCapabilities(context.Background()); err != nil {
		t.Fatalf("inspect golden FFmpeg build: %v", err)
	}
	tuple, err := planner.mediaTuple(context.Background(), input, params, "nvidia",
		hardwareDevice{id: "nvidia-test", fingerprint: strings.Repeat("c", 64)}, "thumbnail")
	if err != nil || len(tuple) != 64 || strings.Contains(tuple, root) {
		t.Fatalf("golden tuple identity was not sanitized and exact: %q, %v", tuple, err)
	}
}

func TestFFmpegGeneratorProducesThumbnailFromStillImageAtZeroTimestamp(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	root := t.TempDir()
	input := filepath.Join(root, "portrait.jpg")
	output := filepath.Join(root, "portrait-thumbnail.jpg")
	portrait := image.NewRGBA(image.Rect(0, 0, 128, 192))
	for y := 0; y < 192; y++ {
		for x := 0; x < 128; x++ {
			portrait.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 96, A: 255})
		}
	}
	file, err := os.Create(input)
	if err != nil {
		t.Fatalf("create still image: %v", err)
	}
	if err := jpeg.Encode(file, portrait, &jpeg.Options{Quality: 90}); err != nil {
		_ = file.Close()
		t.Fatalf("encode still image: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close still image: %v", err)
	}
	params := GenerateThumbnailParams{Width: 64, Height: 64, TimestampMS: 0}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate still-image thumbnail: %v", err)
	}
	if err := validateThumbnail(output, params); err != nil {
		t.Fatalf("validate still-image thumbnail: %v", err)
	}
}

func TestSeekAssetRecipesProduceValidatedGoldenOutputs(t *testing.T) {
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Skip("FFmpeg and FFprobe are required for the golden seek fixture")
	}
	root := t.TempDir()
	input := filepath.Join(root, "seek-golden.mp4")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=c=red:s=640x360:r=30000/1001:d=2",
		"-f", "lavfi", "-i", "color=c=lime:s=640x360:r=15:d=2",
		"-f", "lavfi", "-i", "color=c=blue:s=640x360:r=24:d=2",
		"-filter_complex", "[0:v][1:v][2:v]concat=n=3:v=1:a=0,setpts=PTS+2/TB",
		// Sprite tiles show the first keyframe at or after their time, so
		// each color starts on one.
		"-copyts", "-fps_mode", "vfr", "-force_key_frames", "2,4,6",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create variable-frame-rate seek fixture: %v: %s", err, combined)
	}
	probe := exec.Command(ffprobePath, "-v", "error", "-select_streams", "v:0", "-show_entries",
		"stream=start_time", "-of", "default=nw=1:nk=1", input)
	if output, err := probe.Output(); err != nil || strings.TrimSpace(string(output)) != "2.000000" {
		t.Fatalf("golden fixture does not preserve a non-zero source PTS: %q, %v", output, err)
	}
	generator := ffmpegGenerator{path: ffmpegPath}
	previewParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
		TimestampMS: 1_000, DurationMS: 2_000}
	preview := filepath.Join(root, "preview.mp4")
	if err := generator.Generate(context.Background(), input, preview, previewParams); err != nil {
		t.Fatalf("generate preview: %v", err)
	}
	if err := validateClip(context.Background(), preview, previewParams, ffprobePath); err != nil {
		t.Fatalf("validate preview: %v", err)
	}
	segmentInput := filepath.Join(root, "segment-source.mp4")
	segmentSource := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=c=white:s=320x180:r=25:d=4",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", segmentInput)
	if combined, err := segmentSource.CombinedOutput(); err != nil {
		t.Fatalf("create segmented preview source: %v: %s", err, combined)
	}
	segmentedParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
		DurationMS: 1_500, SegmentMS: 750, SegmentStarts: []int64{0, 2_000}}
	segmented := filepath.Join(root, "segmented-preview.mp4")
	if err := generator.Generate(context.Background(), segmentInput, segmented, segmentedParams); err != nil {
		t.Fatalf("generate segmented preview: %v", err)
	}
	if err := validateSegmentedPreview(context.Background(), segmented, segmentedParams, ffprobePath); err != nil {
		t.Fatalf("validate segmented preview: %v", err)
	}
	// The source's only keyframe is at 0s, so the 2s segment starts there and
	// still keeps its full length.
	segmentedDuration, err := exec.Command(ffprobePath, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", segmented).Output()
	if seconds, parseErr := strconv.ParseFloat(strings.TrimSpace(string(segmentedDuration)), 64); err != nil ||
		parseErr != nil || seconds < 1.4 {
		t.Fatalf("segmented preview duration = %q, %v", segmentedDuration, err)
	}

	spriteParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetSprite), Width: 80, Height: 46,
		DurationMS: 6_000, IntervalMS: 2_000, Columns: 3, Rows: 1}
	sprite := filepath.Join(root, "sprite.jpg")
	if err := generator.Generate(context.Background(), input, sprite, spriteParams); err != nil {
		t.Fatalf("generate sprite: %v", err)
	}
	if err := validateSprite(sprite, spriteParams); err != nil {
		t.Fatalf("validate sprite: %v", err)
	}
	spriteFile, err := os.Open(sprite)
	if err != nil {
		t.Fatalf("open sprite for timeline assertion: %v", err)
	}
	spriteImage, err := jpeg.Decode(spriteFile)
	_ = spriteFile.Close()
	if err != nil {
		t.Fatalf("decode sprite for timeline assertion: %v", err)
	}
	assertDominantSpriteColor(t, spriteImage, 40, 23, 'r')
	assertDominantSpriteColor(t, spriteImage, 120, 23, 'g')
	assertDominantSpriteColor(t, spriteImage, 200, 23, 'b')

	fingerprintParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetFingerprint), DurationMS: 6_000, IntervalMS: 2_000}
	fingerprint := filepath.Join(root, "fingerprint.json")
	if err := generator.Generate(context.Background(), input, fingerprint, fingerprintParams); err != nil {
		t.Fatalf("generate fingerprint: %v", err)
	}
	if err := validateFingerprint(fingerprint); err != nil {
		t.Fatalf("validate fingerprint: %v", err)
	}
	document, err := readFingerprintDocument(fingerprint)
	if err != nil {
		t.Fatalf("read fingerprint: %v", err)
	}
	payload, err := os.ReadFile(fingerprint)
	if err != nil {
		t.Fatalf("read raw fingerprint output: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatalf("decode raw fingerprint output: %v", err)
	}
	if document.Version != "stash-video-phash-v2" || fields["intervalMs"] != nil || fields["hashes"] != nil {
		t.Fatalf("fingerprint output included non-Stash temporal hashes: %s", payload)
	}
	if document.StashVideo.Algorithm != storage.FingerprintStashVideoPHash ||
		document.StashVideo.AlgorithmVersion != storage.FingerprintPHashVersion ||
		len(document.StashVideo.Value) != 16 || document.StashVideo.DurationMS != 6_000 {
		t.Fatalf("unexpected Stash-compatible fingerprint: %+v", document.StashVideo)
	}
	// FFmpeg's scaling is not bit-exact across CPU architectures (see
	// docs/media-fingerprints.md), so the drift check is per architecture:
	// arm64 as first recorded; amd64 from the pinned FFmpeg 8.1.2 in the
	// shipped runtime image, where CI runs this test since it moved into that
	// image (it skipped on the Ubuntu runner, which had no FFmpeg on PATH).
	want, ok := map[string]string{"arm64": "e79c18e3983a671c", "amd64": "e79c1ce39832671c"}[runtime.GOARCH]
	if !ok {
		t.Fatalf("no 25-frame sampling value recorded for %s", runtime.GOARCH)
	}
	if document.StashVideo.Value != want {
		t.Fatalf("Stash-compatible 25-frame sampling drifted: %s, want the %s value %s", document.StashVideo.Value, runtime.GOARCH, want)
	}

	vttParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetVTT), Width: 80, Height: 46,
		DurationMS: 6_000, IntervalMS: 2_000, Columns: 3, SpriteAssetID: "00000000-0000-4000-8000-000000000001"}
	vtt := filepath.Join(root, "seek.vtt")
	if err := generator.Generate(context.Background(), input, vtt, vttParams); err != nil {
		t.Fatalf("generate VTT: %v", err)
	}
	if err := validateVTT(vtt, vttParams); err != nil {
		t.Fatalf("validate VTT: %v", err)
	}
	vttBytes, err := os.ReadFile(vtt)
	if err != nil || !strings.Contains(string(vttBytes), "00:00:00.000 --> 00:00:02.000") ||
		!strings.Contains(string(vttBytes), "00:00:04.000 --> 00:00:06.000") {
		t.Fatalf("VTT cues did not remain aligned to the normalized player clock: %s, %v", vttBytes, err)
	}

	heatmapParams := GenerateThumbnailParams{AssetType: string(storage.SeekAssetHeatmap), DurationMS: 6_000,
		IntervalMS: 1_000}
	heatmap := filepath.Join(root, "heatmap.json")
	if err := generator.Generate(context.Background(), input, heatmap, heatmapParams); err != nil {
		t.Fatalf("generate heatmap: %v", err)
	}
	if err := validateHeatmap(heatmap); err != nil {
		t.Fatalf("validate heatmap: %v", err)
	}
}

func TestGeneratedRenditionProducesValidatedGoldenOutput(t *testing.T) {
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Skip("FFmpeg and FFprobe are required for the generated rendition golden fixture")
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "source.mp4"), filepath.Join(root, "rendition.mp4")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc=size=128x72:rate=25", "-t", "2", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create generated rendition source: %v: %s", err, combined)
	}
	params := GenerateThumbnailParams{AssetType: "transcoded_rendition", Width: 64, Height: 36,
		DurationMS: 2_000, Bitrate: 500_000, StreamPlan: transcode.Plan{Intent: transcode.IntentTranscode,
			Video: transcode.Stream{Action: transcode.ActionTranscode, SourceCodec: "h264", OutputCodec: "h264"},
			Audio: transcode.Stream{Action: transcode.ActionOmit}, Subtitle: transcode.Stream{Action: transcode.ActionOmit}}}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate rendition: %v", err)
	}
	if err := validateTranscodedRendition(context.Background(), output, params, ffprobePath); err != nil {
		t.Fatalf("validate generated rendition: %v", err)
	}
}

func TestHardwareLabTranscodeConformance(t *testing.T) {
	backend := strings.TrimSpace(os.Getenv("VELVET_HARDWARE_BACKEND"))
	if backend == "" {
		t.Skip("VELVET_HARDWARE_BACKEND is not set")
	}
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Fatal("hardware lab requires FFmpeg and FFprobe")
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "hardware-source.mp4"), filepath.Join(root, "hardware-output.mp4")
	create := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc=size=1280x720:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-t", "3", "-c:v", "libx264", "-c:a", "aac", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := create.CombinedOutput(); err != nil {
		t.Fatalf("create hardware fixture: %v: %s", err, combined)
	}
	params := GenerateThumbnailParams{AssetType: "transcoded_rendition", Width: 640, Height: 360,
		DurationMS: 3_000, Bitrate: 1_000_000, StreamPlan: transcode.Plan{Intent: transcode.IntentTranscode,
			Video:    transcode.Stream{Action: transcode.ActionTranscode, SourceCodec: "h264", OutputCodec: "h264"},
			Audio:    transcode.Stream{Action: transcode.ActionTranscode, SourceCodec: "aac", OutputCodec: "aac"},
			Subtitle: transcode.Stream{Action: transcode.ActionOmit}}}
	planner := newFFmpegPlanner(ffmpegPath, ffprobePath)
	plan, err := planner.Plan(context.Background(), input, params)
	if err != nil {
		t.Fatalf("plan hardware transcode: %v", err)
	}
	var executor *PlannedExecutor
	for index := range plan.Executors {
		if plan.Executors[index].Name == backend {
			executor = &plan.Executors[index]
			break
		}
	}
	if executor == nil || executor.CapabilityKey == "" {
		t.Fatalf("backend %q was not proven eligible: %#v", backend, plan.Capabilities)
	}
	if err := executor.Generator.Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("execute hardware transcode: %v", err)
	}
	if err := validateTranscodedRendition(context.Background(), output, params, ffprobePath); err != nil {
		t.Fatalf("validate hardware output: %v", err)
	}
	t.Logf("hardware conformance backend=%s capability=%s output=validated", backend, executor.CapabilityKey)
}

func TestGeneratedRenditionValidationAcceptsFullLengthAndRejectsWrongStreamGraph(t *testing.T) {
	root := t.TempDir()
	probe := filepath.Join(root, "ffprobe")
	valid := `{"streams":[{"codec_type":"video","codec_name":"h264","width":1280,"height":720,"pix_fmt":"yuv420p","color_transfer":"bt709"},{"codec_type":"audio","codec_name":"aac"}],"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"3600.000"}}`
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nprintf '%s' '"+valid+"'\n"), 0o700); err != nil {
		t.Fatalf("write probe: %v", err)
	}
	params := GenerateThumbnailParams{Width: 1920, Height: 1080, DurationMS: 3_600_000,
		StreamPlan: transcode.Plan{Video: transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
			Audio:    transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "aac"},
			Subtitle: transcode.Stream{Action: transcode.ActionOmit}}}
	if err := validateTranscodedRendition(context.Background(), "ignored.mp4", params, probe); err != nil {
		t.Fatalf("full-length rendition was rejected: %v", err)
	}
	params.StreamPlan.Audio.OutputCodec = "opus"
	if err := validateTranscodedRendition(context.Background(), "ignored.mp4", params, probe); err == nil {
		t.Fatal("validator accepted output with the wrong audio codec")
	}
}

func assertDominantSpriteColor(t *testing.T, source image.Image, x, y int, expected byte) {
	t.Helper()
	r, g, b, _ := source.At(x, y).RGBA()
	if (expected == 'r' && !(r > g*2 && r > b*2)) ||
		(expected == 'g' && !(g > r*2 && g > b*2)) ||
		(expected == 'b' && !(b > r*2 && b > g*2)) {
		t.Fatalf("sprite tile at %d,%d was not %c-dominant: r=%d g=%d b=%d", x, y, expected, r, g, b)
	}
}

func TestFFmpegGeneratorProducesRequestedDurationClipFromStillImage(t *testing.T) {
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Skip("FFmpeg and FFprobe are required")
	}
	root := t.TempDir()
	input := filepath.Join(root, "still.jpg")
	file, err := os.Create(input)
	if err != nil {
		t.Fatalf("create still image: %v", err)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 128, 72))
	canvas.Set(0, 0, color.White)
	if err := jpeg.Encode(file, canvas, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode still image: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close still image: %v", err)
	}
	output := filepath.Join(root, "clip.mp4")
	params := GenerateThumbnailParams{Width: 127, Height: 127, DurationMS: 1500}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate clip: %v", err)
	}
	if err := validateClip(context.Background(), output, params, ffprobePath); err != nil {
		t.Fatalf("validate clip: %v", err)
	}
}

func TestFFmpegGeneratorHonorsClipStartOffset(t *testing.T) {
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Skip("FFmpeg and FFprobe are required")
	}
	root := t.TempDir()
	input := filepath.Join(root, "timeline.mp4")
	create := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"color=c=red:s=64x64:d=1", "-f", "lavfi", "-i", "color=c=blue:s=64x64:d=1",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0", "-r", "25", "-pix_fmt", "yuv420p", "-y", input)
	if output, err := create.CombinedOutput(); err != nil {
		t.Fatalf("create timeline: %v: %s", err, output)
	}
	clip := filepath.Join(root, "offset.mp4")
	params := GenerateThumbnailParams{Width: 64, Height: 64, TimestampMS: 1000, DurationMS: 500}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, clip, params); err != nil {
		t.Fatalf("generate offset clip: %v", err)
	}
	if err := validateClip(context.Background(), clip, params, ffprobePath); err != nil {
		t.Fatalf("validate offset clip: %v", err)
	}
	frame := filepath.Join(root, "offset.jpg")
	extract := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", clip, "-frames:v", "1", "-y", frame)
	if output, err := extract.CombinedOutput(); err != nil {
		t.Fatalf("extract offset frame: %v: %s", err, output)
	}
	file, err := os.Open(frame)
	if err != nil {
		t.Fatalf("open offset frame: %v", err)
	}
	decoded, err := jpeg.Decode(file)
	_ = file.Close()
	if err != nil {
		t.Fatalf("decode offset frame: %v", err)
	}
	red, _, blue, _ := decoded.At(32, 32).RGBA()
	if blue <= red {
		t.Fatalf("clip did not seek into the blue segment: red=%d blue=%d", red, blue)
	}
}

func TestVideoLayoutReadsCodecPixelFormatAndProfile(t *testing.T) {
	layout := parseVideoLayout("codec_name=hevc\nprofile=Main 10\nwidth=7680\nheight=3840\npix_fmt=yuv420p\n")
	if layout != (videoLayout{codec: "hevc", pixelFormat: "yuv420p", profile: "Main 10", width: 7680, height: 3840}) {
		t.Fatalf("layout = %#v", layout)
	}
	if layout := parseVideoLayout(""); layout != (videoLayout{}) {
		t.Fatalf("empty probe = %#v", layout)
	}
}

func TestServiceMovesAnUnsupportedSourceToSoftwareWithoutBlamingTheGPU(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	var results []string
	planner := recordingPlanner{results: &results, staticPlanner: staticPlanner{executors: []PlannedExecutor{
		{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg",
			Generator: generatedAssetGeneratorStub{err: fmt.Errorf("%w: wmv3 Main", errHardwareUnsupported)}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg fallback")}},
	}}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)

	asset, err := service.Run(context.Background(), "asset-1", "job-1")
	if err != nil || asset.Status != string(storage.GeneratedAssetReady) || repository.failedAttemptCode != "hardware_unsupported" {
		t.Fatalf("unsupported source did not move to software: %#v, %#v, %v", asset, repository, err)
	}
	for _, result := range results {
		if strings.HasPrefix(result, "vaapi:") {
			t.Fatalf("executor health results = %v, want none for the GPU", results)
		}
	}
}

func TestFingerprintPlanSkipsQuarantinedVAAPI(t *testing.T) {
	service := &Service{
		clip: ffmpegGenerator{path: "ffmpeg"},
		planner: sensingPlanner{
			capability:  Capability{Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128"},
			found:       true,
			quarantined: map[string]bool{"vaapi:vaapi-abc:perceptual_fingerprint:ffmpeg": true},
		},
	}
	plan := service.fingerprintPlan(context.Background())
	if len(plan.Executors) != 1 || plan.Executors[0].Name != "software" {
		t.Fatalf("quarantined fingerprint plan = %#v", plan.Executors)
	}
	if service.FingerprintHardwareReady(context.Background()) {
		t.Fatal("a quarantined device reports hardware fingerprinting ready")
	}
}

// TestHardwareLabFingerprintParity proves on lab hardware that decoding pHash
// frames on the GPU yields the same Stash pHash as software decoding.
func TestHardwareLabFingerprintParity(t *testing.T) {
	backend := strings.TrimSpace(os.Getenv("VELVET_HARDWARE_BACKEND"))
	if backend == "" {
		t.Skip("VELVET_HARDWARE_BACKEND is not set")
	}
	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobePath, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Fatal("hardware lab requires FFmpeg and FFprobe")
	}
	var candidate hardwareCandidate
	for _, item := range hardwareCandidates {
		if item.backend == backend {
			candidate = item
		}
	}
	if candidate.hwaccel == "" {
		t.Fatalf("unknown hardware backend %q", backend)
	}
	device, visible := selectHardwareDevice(candidate)
	if !visible {
		t.Fatalf("no %s device is visible", backend)
	}
	root := t.TempDir()
	for _, source := range []struct{ name, filter, codec, pixelFormat string }{
		{"h264-1080p.mp4", "testsrc2=size=1920x1080:rate=30,noise=alls=20:allf=t", "libx264", "yuv420p"},
		{"hevc-2160p.mp4", "mandelbrot=size=3840x2160:rate=30", "libx265", "yuv420p"},
		{"hevc10-2160p.mp4", "testsrc2=size=3840x2160:rate=30", "libx265", "yuv420p10le"},
	} {
		input := filepath.Join(root, source.name)
		create := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i", source.filter,
			"-t", "10", "-c:v", source.codec, "-pix_fmt", source.pixelFormat, "-y", input)
		if combined, err := create.CombinedOutput(); err != nil {
			t.Fatalf("create %s: %v: %s", source.name, err, combined)
		}
		probed, err := probeStashPHashSource(context.Background(), ffprobePath, input)
		if err != nil {
			t.Fatalf("probe %s: %v", source.name, err)
		}
		started := time.Now()
		software, err := (ffmpegGenerator{path: ffmpegPath}).sampleStashVideoPHash(context.Background(), input, probed)
		if err != nil {
			t.Fatalf("software pHash for %s: %v", source.name, err)
		}
		softwareElapsed, started := time.Since(started), time.Now()
		hardware, err := (ffmpegGenerator{path: ffmpegPath, hwaccel: candidate.hwaccel, device: device.argument,
			probePath: ffprobePath}).sampleStashVideoPHash(context.Background(), input, probed)
		if err != nil {
			t.Fatalf("%s pHash for %s: %v", backend, source.name, err)
		}
		t.Logf("%s: software %s, %s %s", source.name, softwareElapsed.Round(time.Millisecond), backend,
			time.Since(started).Round(time.Millisecond))
		if hardware != software {
			t.Fatalf("%s pHash for %s = %016x, software = %016x", backend, source.name, hardware, software)
		}
	}
}

func TestStreamDamageReportNamesCorruptionOnly(t *testing.T) {
	for _, stderr := range []string{
		"[hevc @ 0x55d346380740] CABAC_MAX_BIN : 7\n",
		"[hevc @ 0x55d346380740] The cu_qp_delta -1094995529 is outside the valid range [-26, 25].\n",
		"[hevc @ 0x636f3d1ee1c0] Invalid NAL unit size (0 > 19704).\n[hevc @ 0x636f3d1ee1c0] Error splitting the input into NAL units.\n",
		"[h264 @ 0x1] error while decoding MB 12 34, bytestream -5\n[h264 @ 0x1] concealing 812 DC, 812 AC, 812 MV errors in P frame\n",
	} {
		if streamDamageReport(stderr) == "" {
			t.Errorf("damage in %q was not reported", stderr)
		}
	}
	// These appear on intact sources whose pHash matches Stash.
	for _, stderr := range []string{"", "[hevc @ 0x5ad5c040e080] Duplicate POC in a sequence: 80.\n"} {
		if report := streamDamageReport(stderr); report != "" {
			t.Errorf("intact stderr %q reported damage %q", stderr, report)
		}
	}
}

type recordingPlanner struct {
	staticPlanner
	results *[]string
}

func (planner recordingPlanner) RecordResult(key string, succeeded bool) {
	*planner.results = append(*planner.results, fmt.Sprintf("%s=%v", key, succeeded))
}

func TestServiceSkipsDamagedSourceWithoutFallbackOrBlamingTheExecutor(t *testing.T) {
	mediaRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
		t.Fatalf("write media fixture: %v", err)
	}
	// The skip applies to any planned asset; a thumbnail reaches the planner.
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset:     storage.GeneratedAsset{ID: "asset-1", Parameters: []byte(`{"width":640,"height":360,"timestampMs":1000}`)},
		Locations: []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}}, StorageKey: "asset-1.jpg",
	}}
	var results []string
	planner := recordingPlanner{results: &results, staticPlanner: staticPlanner{executors: []PlannedExecutor{
		{Name: "vaapi", CapabilityKey: "vaapi:test:thumbnail:ffmpeg",
			Generator: generatedAssetGeneratorStub{err: fmt.Errorf("extract frame at 1.000s: %w", errMediaDamaged)}},
		{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("unused")}},
	}}}
	service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)

	_, err := service.Run(context.Background(), "asset-1", "job-1")
	var runErr *RunError
	if !errors.As(err, &runErr) || runErr.Code != "media_damaged" || runErr.Retryable ||
		repository.failedAssetCode != "media_damaged" || repository.completed {
		t.Fatalf("damaged source was not skipped: repository=%#v err=%v", repository, err)
	}
	if len(repository.executors) != 1 || repository.executors[0] != "vaapi" {
		t.Fatalf("executors = %v, want no software retry of a damaged source", repository.executors)
	}
	if len(results) != 0 {
		t.Fatalf("executor health results = %v, want none for a damaged source", results)
	}
}

func TestWindowedPreviewBoundsKeyframeDriftAndKeepsBothEdges(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required to verify preview cuts")
	}
	root := t.TempDir()
	input, output := filepath.Join(root, "source.mp4"), filepath.Join(root, "preview.mp4")
	source := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=c=red:s=64x48:r=25:d=1",
		"-f", "lavfi", "-i", "color=c=green:s=64x48:r=25:d=1",
		"-f", "lavfi", "-i", "color=c=yellow:s=64x48:r=25:d=1.25",
		"-f", "lavfi", "-i", "color=c=blue:s=64x48:r=25:d=1",
		// Eight black/white tiles along the top encode the source frame index.
		"-filter_complex", "[0:v][1:v][2:v][3:v]concat=n=4:v=1:a=0,"+
			"geq=lum='if(lt(Y,16),16+219*mod(floor(N/pow(2,floor(X/8))),2),lum(X,Y))':"+
			"cb='if(lt(Y,8),128,cb(X,Y))':cr='if(lt(Y,8),128,cr(X,Y))'", "-c:v", "libx264",
		"-g", "200", "-sc_threshold", "0", "-y", input)
	if combined, err := source.CombinedOutput(); err != nil {
		t.Fatalf("create fixture with one keyframe at the intro: %v: %s", err, combined)
	}
	generator := ffmpegGenerator{path: ffmpeg}
	ctx := context.Background()
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 64, Height: 48,
		SegmentStarts: []int64{1_000, 1_750, 2_500}, SegmentMS: 750, WindowedPreview: true}
	if err := generator.Generate(ctx, input, output, params); err != nil {
		t.Fatal(err)
	}
	pixels, err := exec.Command(ffmpeg, "-v", "error", "-i", output,
		"-pix_fmt", "rgb24", "-f", "rawvideo", "-").Output()
	const frameBytes = 64 * 48 * 3
	if err != nil || len(pixels) < 53*frameBytes || len(pixels)%frameBytes != 0 {
		t.Fatalf("preview has incomplete excerpts: %d frames, %v", len(pixels)/frameBytes, err)
	}
	previous := -1
	for offset := 0; offset < len(pixels); offset += frameBytes {
		frame := pixels[offset : offset+frameBytes]
		sourceFrame := 0
		for bit := range 8 {
			if frame[(8*64+8*bit+4)*3] > 127 {
				sourceFrame |= 1 << bit
			}
		}
		sourceMS := sourceFrame * 40
		if sourceMS < 1_000 || sourceMS >= 3_250 {
			t.Fatalf("preview frame %d came from %d ms outside the sampling window", offset/frameBytes, sourceMS)
		}
		if sourceFrame <= previous {
			t.Fatalf("preview frame %d at %d ms overlaps the preceding frame at %d ms", offset/frameBytes, sourceMS, previous*40)
		}
		previous = sourceFrame
		center := (24*64 + 32) * 3
		r, g, b := frame[center], frame[center+1], frame[center+2]
		if g <= 100 || b >= 30 {
			t.Fatalf("preview frame %d included intro or outro: rgb(%d, %d, %d)", offset/frameBytes, r, g, b)
		}
		if (offset == 0 && (r >= 30 || sourceMS != 1_000)) ||
			(offset+frameBytes == len(pixels) && (r <= 200 || sourceMS != 3_240)) {
			t.Fatalf("preview missed a window edge: frame %d is rgb(%d, %d, %d) from %d ms", offset/frameBytes, r, g, b, sourceMS)
		}
	}
}
