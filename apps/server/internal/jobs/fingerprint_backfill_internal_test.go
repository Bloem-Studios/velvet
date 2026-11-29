package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// parkedAssetRunner holds every generated asset job until the service closes,
// so a test observes only what the scheduler queued.
type parkedAssetRunner struct{}

func (parkedAssetRunner) Run(ctx context.Context, _, _ string) (storage.GeneratedAsset, error) {
	<-ctx.Done()
	return storage.GeneratedAsset{}, ctx.Err()
}

func (parkedAssetRunner) Capabilities(context.Context) ([]generatedassets.Capability, error) {
	return []generatedassets.Capability{}, nil
}

// The fake runs no hardware: fingerprints decode in software, no playback
// encoder is sensed and capability results are not recorded.
func (parkedAssetRunner) FingerprintHardwareReady(context.Context) bool { return false }

func (parkedAssetRunner) SensedPlaybackEncoder(context.Context) (generatedassets.Capability, bool, error) {
	return generatedassets.Capability{}, false, nil
}

func (parkedAssetRunner) RecordCapabilityResult(string, bool) {}

type backfillFixture struct {
	database *storage.Database
	library  storage.Library
	source   storage.LibrarySource
}

func newBackfillFixture(t *testing.T) backfillFixture {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Fingerprint backfill"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return backfillFixture{database: database, library: library, source: source}
}

// addVideo observes and inspects one video and returns its blob and rendition.
func (fixture backfillFixture) addVideo(t *testing.T, name string, digit byte, durationMS int64) (string, string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := fixture.database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: fixture.library.ID,
		SourceID: fixture.source.ID, RelativePath: name, SHA256: strings.Repeat(string(digit), 64), Size: 100,
		ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	inspection, err := fixture.database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.database.CompleteInspection(ctx, storage.InspectionResult{BlobID: inspection.BlobID,
		Container: "mp4", VideoCodec: "h264", Width: 1280, Height: 720, DurationMS: durationMS}); err != nil {
		t.Fatal(err)
	}
	targets, err := fixture.database.ListMissingFingerprintGenerationTargets(ctx, 500)
	if err != nil {
		t.Fatal(err)
	}
	renditionID := ""
	for _, target := range targets {
		if target.BlobID == inspection.BlobID {
			renditionID = target.RenditionID
		}
	}
	time.Sleep(2 * time.Millisecond)
	return inspection.BlobID, renditionID
}

func (fixture backfillFixture) hasFingerprintAsset(t *testing.T, blobID, renditionID string) bool {
	t.Helper()
	_, _, created, err := fixture.database.RequestSeekAsset(context.Background(), fixture.library.ID, blobID,
		"verify-"+blobID, storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint,
			RenditionID: renditionID, IntervalMS: 10_000})
	if err != nil {
		t.Fatalf("verify fingerprint asset: %v", err)
	}
	return !created
}

// failWithoutAttempt fails the asset's current job before any executor
// attempt starts, as a missing source does, so attempt_count stays put.
func (fixture backfillFixture) failWithoutAttempt(t *testing.T, assetID, jobID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := fixture.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
		t.Fatalf("claim fingerprint asset: %v", err)
	}
	if err := fixture.database.FailGeneratedAsset(ctx, assetID, jobID, "software_generation_failed",
		"The media asset could not be generated."); err != nil {
		t.Fatalf("fail fingerprint asset: %v", err)
	}
}

func TestFingerprintBackfillWalksPastFailuresItCannotRepairAgain(t *testing.T) {
	ctx := context.Background()
	fixture := newBackfillFixture(t)
	stuckBlob, stuckRendition := fixture.addVideo(t, "stuck.mp4", 'a', 60_000)
	nextBlob, nextRendition := fixture.addVideo(t, "next.mp4", 'b', 60_000)

	asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, stuckBlob,
		"stash-compatible-video-phash-"+stuckBlob, storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint,
			RenditionID: stuckRendition, IntervalMS: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	fixture.failWithoutAttempt(t, asset.ID, job.ID)
	_, repairJob, created, err := fixture.database.RegenerateThumbnail(ctx, fixture.library.ID, asset.ID,
		fmt.Sprintf("fingerprint-repair-%s-%d", asset.ID, 0), false)
	if err != nil || !created {
		t.Fatalf("seed repair job: created=%t err=%v", created, err)
	}
	fixture.failWithoutAttempt(t, asset.ID, repairJob.ID)

	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	t.Cleanup(func() { _ = service.Close() })
	service.fingerprintBatch = 1
	for pass := 0; pass < 3; pass++ {
		if err := service.scheduleMissingMediaFingerprints(ctx); err != nil {
			t.Fatalf("backfill pass %d: %v", pass, err)
		}
	}
	if !fixture.hasFingerprintAsset(t, nextBlob, nextRendition) {
		t.Fatal("backfill kept revisiting an already repaired failure and never reached the next video")
	}
}

func TestFingerprintBackfillSkipsVideosTooLongToFingerprint(t *testing.T) {
	ctx := context.Background()
	fixture := newBackfillFixture(t)
	fixture.addVideo(t, "endless.mp4", 'c', 1_200_000_001)
	nextBlob, nextRendition := fixture.addVideo(t, "next.mp4", 'd', 60_000)

	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	t.Cleanup(func() { _ = service.Close() })
	service.fingerprintBatch = 1
	for pass := 0; pass < 2; pass++ {
		if err := service.scheduleMissingMediaFingerprints(ctx); err != nil {
			t.Fatalf("backfill pass %d: %v", pass, err)
		}
	}
	if !fixture.hasFingerprintAsset(t, nextBlob, nextRendition) {
		t.Fatal("an unfingerprintable video kept the backfill from reaching the next video")
	}
}

func TestFingerprintWorkerCapsFollowConfiguration(t *testing.T) {
	service, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cap(service.fingerprintWorkers) != 2 || cap(service.softwareFingerprintWorkers) != 1 {
		t.Fatalf("default caps = %d/%d", cap(service.fingerprintWorkers), cap(service.softwareFingerprintWorkers))
	}
	service.SetFingerprintWorkers(6, 4)
	if cap(service.fingerprintWorkers) != 6 || cap(service.softwareFingerprintWorkers) != 4 {
		t.Fatalf("configured caps = %d/%d", cap(service.fingerprintWorkers), cap(service.softwareFingerprintWorkers))
	}
	service.SetFingerprintWorkers(3, 8)
	if cap(service.softwareFingerprintWorkers) != 3 {
		t.Fatalf("software cap exceeded the lane: %d", cap(service.softwareFingerprintWorkers))
	}
	service.SetFingerprintWorkers(0, 0)
	if cap(service.fingerprintWorkers) != 2 || cap(service.softwareFingerprintWorkers) != 1 {
		t.Fatalf("unset caps = %d/%d", cap(service.fingerprintWorkers), cap(service.softwareFingerprintWorkers))
	}
}
