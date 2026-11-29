package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// failedThumbnail is a library holding one inspected file whose thumbnail
// failed once, as startup recovery finds it.
func failedThumbnail(t *testing.T) (*storage.Database, string, storage.GeneratedAsset) {
	t.Helper()
	database := storagetest.Open(t)
	libraryID, asset := failedThumbnailOn(t, database)
	return database, libraryID, asset
}

// failedThumbnailOn is failedThumbnail on database.
func failedThumbnailOn(t *testing.T, database *storage.Database) (string, storage.GeneratedAsset) {
	t.Helper()
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Regeneration race"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene.mp4", SHA256: strings.Repeat("e", 64), Size: 100, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	inspection, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: inspection.BlobID,
		Container: "mp4", VideoCodec: "h264", Width: 1920, Height: 1080, DurationMS: 60_000}); err != nil {
		t.Fatal(err)
	}
	asset, job, _, err := database.RequestThumbnail(ctx, library.ID, inspection.BlobID, "race-thumbnail",
		storage.ThumbnailParameters{Width: 640, Height: 360})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.StartGeneratedAssetAttempt(ctx, asset.ID, job.ID, "test", "test:software"); err != nil {
		t.Fatal(err)
	}
	if err := database.FailGeneratedAsset(ctx, asset.ID, job.ID, "generation_failed", "fixture failure"); err != nil {
		t.Fatal(err)
	}
	asset, err = database.GetGeneratedAsset(ctx, library.ID, asset.ID)
	if err != nil || asset.Status != string(storage.GeneratedAssetFailed) {
		t.Fatalf("fixture asset = %+v, %v; want failed", asset, err)
	}
	return library.ID, asset
}

// A race: startup recovery read a failed
// asset, and before it queued it again another repair queued it and a
// worker claimed it. The guarded update then matched no row and the repair
// failed with "invalid generated asset", which failed startup. An asset that
// is already pending or running is already scheduled: the repair creates
// nothing and succeeds, and the worker's claim is untouched.
func TestARegenerationThatLosesTheRaceToAWorkerIsAlreadyScheduled(t *testing.T) {
	ctx := context.Background()
	database, libraryID, asset := failedThumbnail(t)
	var claimedJob string
	reset := storage.SetRegenerateAfterAssetReadForTest(func() {
		// Run once: a concurrent repair queues the asset and a worker claims it.
		storage.SetRegenerateAfterAssetReadForTest(nil)
		_, other, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "concurrent-repair", false)
		if err != nil || !created {
			t.Errorf("concurrent repair = %v, created %t", err, created)
			return
		}
		if _, err := database.ClaimGeneratedAsset(ctx, asset.ID, other.ID); err != nil {
			t.Errorf("worker claim: %v", err)
			return
		}
		claimedJob = other.ID
	})
	defer reset()
	_, job, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "startup-recovery", false)
	if err != nil {
		t.Fatalf("a repair that lost the race to a worker failed: %v", err)
	}
	if created {
		t.Fatalf("a repair that lost the race created job %s beside the worker's %s", job.ID, claimedJob)
	}
	current, err := database.GetGeneratedAsset(ctx, libraryID, asset.ID)
	if err != nil || current.Status != string(storage.GeneratedAssetRunning) || current.JobID != claimedJob {
		t.Fatalf("asset after the race = %+v, %v; want running under the worker's job %s", current, err, claimedJob)
	}
	if job.ID != "" && job.ID != claimedJob {
		t.Fatalf("the repair reported job %s, not the job that holds the asset (%s)", job.ID, claimedJob)
	}
	if _, err := database.GetJob(ctx, libraryID, job.ID); job.ID != "" && err != nil {
		t.Fatalf("the reported job does not exist: %v", err)
	}
}
