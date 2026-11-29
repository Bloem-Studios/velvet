package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// waitFixture is a database with one enabled source holding one inspected
// video and a thumbnail of it.
type waitFixture struct {
	database  *storage.Database
	raw       *sql.DB
	library   storage.Library
	thumbnail storage.GeneratedAsset
	job       storage.Job
}

func newWaitFixture(t *testing.T) waitFixture {
	t.Helper()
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
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Waits"})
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
		RelativePath: "video.mp4", SHA256: strings.Repeat("d", 64), Size: 100, ModifiedAt: now,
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
	thumbnail, job, _, err := database.RequestThumbnail(ctx, library.ID, inspection.BlobID, "waits",
		storage.ThumbnailParameters{Width: 640, Height: 360, RecipeVersion: "waits-v1"})
	if err != nil {
		t.Fatal(err)
	}
	return waitFixture{database: database, raw: raw, library: library, thumbnail: thumbnail, job: job}
}

// The source wait sweep runs when the job service
// starts (and then every sourceWaitSweepInterval): a wait whose source is
// enabled again, which no resume caught, is queued again.
func TestTheSourceWaitSweepRunsWhenTheServiceStarts(t *testing.T) {
	ctx := context.Background()
	fixture := newWaitFixture(t)
	// A stranded wait: failed as source_disabled, its source enabled.
	if _, err := fixture.raw.ExecContext(ctx, `UPDATE generated_assets SET status = 'failed',
		error_code = 'source_disabled' WHERE id = $1`, fixture.thumbnail.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.raw.ExecContext(ctx, `UPDATE operational_jobs SET status = 'failed' WHERE id = $1`,
		fixture.job.ID); err != nil {
		t.Fatal(err)
	}
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		asset, err := fixture.database.GetGeneratedAsset(ctx, fixture.library.ID, fixture.thumbnail.ID)
		if err != nil {
			t.Fatal(err)
		}
		if asset.Status != string(storage.GeneratedAssetFailed) && asset.JobID != fixture.job.ID {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stranded wait is still %s (%s) after the service started", asset.Status, asset.Error.Code)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// deferringAssetRunner defers every run, as a claim whose locks timed out does.
type deferringAssetRunner struct{ parkedAssetRunner }

func (deferringAssetRunner) Run(context.Context, string, string) (storage.GeneratedAsset, error) {
	return storage.GeneratedAsset{}, &generatedassets.RunError{Code: "claim_deferred", Retryable: true,
		Deferred: true, Cause: storage.ErrGeneratedAssetClaimDeferred}
}

// A deferred run returns its job to the queue with
// its attempt given back, records no failure and leaves the asset pending.
func TestADeferredRunRequeuesItsJob(t *testing.T) {
	ctx := context.Background()
	fixture := newWaitFixture(t)
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(deferringAssetRunner{})
	t.Cleanup(func() { _ = service.Close() })
	leased, err := fixture.database.ClaimJob(ctx, fixture.job.ID, service.workerID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if next := service.runGeneratedAsset(ctx, leased); next != nil {
		t.Fatalf("a deferred run asked to run again at once: %+v", next)
	}
	job, err := fixture.database.GetJob(ctx, fixture.library.ID, fixture.job.ID)
	if err != nil || job.Status != storage.JobQueued || job.Attempt != leased.Attempt-1 || job.Error.Code != "" {
		t.Fatalf("job after a deferral = %+v, %v; want it queued, attempt given back, no error", job, err)
	}
	asset, err := fixture.database.GetGeneratedAsset(ctx, fixture.library.ID, fixture.thumbnail.ID)
	if err != nil || asset.Status != string(storage.GeneratedAssetPending) || asset.Error.Code != "" {
		t.Fatalf("asset after a deferral = %s (%s), %v; want it pending", asset.Status, asset.Error.Code, err)
	}
}

// A sweep run that reaches its bound with waits
// left runs again shortly, keeping what it queued, until they are drained,
// rather than leaving the rest for the next interval. Scaled down: pages of
// 2, so 100 waits a run, 250 waits, an interval of an hour.
func TestASweepThatReachesItsBoundDrainsTheRestPromptly(t *testing.T) {
	ctx := context.Background()
	fixture := newWaitFixture(t)
	var columns []string
	rows, err := fixture.raw.QueryContext(ctx, `SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'generated_assets' ORDER BY ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	_ = rows.Close()
	values := make([]string, len(columns))
	for index, column := range columns {
		switch column {
		case "id":
			values[index] = "'drain-' || i"
		case "identity_digest":
			values[index] = "'drain-identity-' || i"
		case "status":
			values[index] = "'failed'"
		case "error_code":
			values[index] = "'source_disabled'"
		case "job_id":
			values[index] = "NULL"
		default:
			values[index] = "t." + column
		}
	}
	const waits = 250
	if _, err := fixture.raw.ExecContext(ctx, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1
		FROM n WHERE i < %d) INSERT INTO generated_assets (%s) SELECT %s FROM generated_assets t, n WHERE t.id = $1`,
		waits, strings.Join(columns, ", "), strings.Join(values, ", ")), fixture.thumbnail.ID); err != nil {
		t.Fatal(err)
	}
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	service.sourceWaitSweepInterval = time.Hour
	service.sourceWaitSweepBatch = 2
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		var left int
		if err := fixture.raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM generated_assets WHERE id LIKE 'drain-%'
			AND status = 'failed'`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d waits still waiting; want them drained without waiting for the next interval", left,
				waits)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// stuckSweeper always stops at its bound having queued nothing, as a sweep
// does when the waits it reaches stay locked.
type stuckSweeper struct{ runs atomic.Int64 }

func (sweeper *stuckSweeper) ReconcileSourceWaits(context.Context, int) (int, error) {
	sweeper.runs.Add(1)
	return 0, storage.ErrSourceWaitsRemain
}

// A sweep that stops at its bound having queued
// nothing (its waits stay locked) does not run again a second later, over and
// over: it waits for the next interval. One that made progress still drains
// promptly (TestASweepThatReachesItsBoundDrainsTheRestPromptly).
func TestASweepThatMakesNoProgressWaitsForTheNextInterval(t *testing.T) {
	ctx := context.Background()
	fixture := newWaitFixture(t)
	service, err := New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(parkedAssetRunner{})
	service.sourceWaitSweepInterval = time.Hour
	sweeper := &stuckSweeper{}
	service.sourceWaits = sweeper
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3500 * time.Millisecond)
	if runs := sweeper.runs.Load(); runs != 1 {
		t.Fatalf("a sweep that queued nothing ran %d times in 3.5 s; want once, then the next interval", runs)
	}
}
