package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Reopening a source resets an asset's attempts,
// but the presentation repair keys it used before stay taken. After the
// reopened job fails once, the next walk must queue a new repair, not find
// the historical job under presentation-repair-<asset>-1 and stop for good.
func TestAReopenedAssetGetsANewPresentationRepair(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	update := func(query string, args ...any) {
		t.Helper()
		if _, err := raw.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Reopened"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "video.mp4", SHA256: strings.Repeat("c", 64), Size: 100, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	inspection, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: inspection.BlobID,
		Container: "mp4", VideoCodec: "h264", Width: 1280, Height: 720, DurationMS: 60_000}); err != nil {
		t.Fatal(err)
	}
	thumbnail, _, _, err := database.RequestThumbnail(ctx, library.ID, inspection.BlobID, "presentation-thumbnail",
		storage.ThumbnailParameters{Width: 640, Height: 360, RecipeVersion: "presentation-v1"})
	if err != nil {
		t.Fatal(err)
	}
	// Its history: it failed once and was repaired under
	// presentation-repair-<asset>-1, and that repair failed too.
	update(`UPDATE generated_assets SET status = 'failed', attempt_count = 1,
		error_code = 'software_generation_failed' WHERE id = $1`, thumbnail.ID)
	_, historical, created, err := database.RegenerateThumbnail(ctx, library.ID, thumbnail.ID,
		fmt.Sprintf("presentation-repair-%s-1", thumbnail.ID), false)
	if err != nil || !created {
		t.Fatalf("historical repair: created=%t err=%v", created, err)
	}
	update(`UPDATE generated_assets SET status = 'failed', attempt_count = 2,
		error_code = 'software_generation_failed' WHERE id = $1`, thumbnail.ID)
	update(`UPDATE operational_jobs SET status = 'failed' WHERE id = $1`, historical.ID)
	// Its source was saved relative, so startup disabled it; given an
	// absolute locator, enabling it reopens the asset, attempts reset.
	update(`UPDATE library_sources SET locator = 'legacy/media', locator_hash = 'legacy' WHERE id = $1`, source.ID)
	if _, err := database.DisableUnresolvedSources(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateLibrarySource(ctx, source.ID, storage.CreateLibrarySourceParams{Name: "Legacy",
		Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.GetGeneratedAsset(ctx, library.ID, thumbnail.ID)
	if err != nil || reopened.Status != string(storage.GeneratedAssetPending) || reopened.AttemptCount != 0 ||
		reopened.JobID == historical.ID {
		t.Fatalf("reopened asset = %+v, %v; want it pending on a new job, attempts reset", reopened, err)
	}
	// The reopened job fails once.
	update(`UPDATE generated_assets SET status = 'failed', attempt_count = 1,
		error_code = 'software_generation_failed' WHERE id = $1`, thumbnail.ID)
	update(`UPDATE operational_jobs SET status = 'failed' WHERE id = $1`, reopened.JobID)
	failed, err := database.GetGeneratedAsset(ctx, library.ID, thumbnail.ID)
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	t.Cleanup(func() { _ = service.Close() })
	launched, err := service.launchPresentationAsset(ctx, library.ID, failed, storage.Job{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if launched != 1 {
		t.Fatalf("the walk after the reopened job failed launched %d repairs; want a new one", launched)
	}
	after, err := database.GetGeneratedAsset(ctx, library.ID, thumbnail.ID)
	if err != nil || after.JobID == historical.ID || after.JobID == reopened.JobID {
		t.Fatalf("after the walk the asset's job = %s, %v; want a new repair job", after.JobID, err)
	}
	// The same failure walked again is the same repair: nothing more.
	if again, err := service.launchPresentationAsset(ctx, library.ID, failed, storage.Job{}, false); err != nil ||
		again != 0 {
		t.Fatalf("the same walk again launched %d repairs, %v; want none", again, err)
	}
}
