package storage

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"
)

// setCatalogDataRepairBounds bounds the repairs' batches for one test.
func setCatalogDataRepairBounds(t *testing.T, deadline, lock time.Duration) {
	t.Helper()
	previousDeadline, previousLock := catalogDataRepairBatchDeadline, catalogDataRepairLockTimeout
	catalogDataRepairBatchDeadline, catalogDataRepairLockTimeout = deadline, lock
	t.Cleanup(func() {
		catalogDataRepairBatchDeadline, catalogDataRepairLockTimeout = previousDeadline, previousLock
	})
}

// waitUntilBlockedBy waits until a session of database waits on a lock pid
// holds, and reports whether one did.
func waitUntilBlockedBy(t *testing.T, ctx context.Context, database *Database, pid int) bool {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := database.sql.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid)))`,
			pid).Scan(&waiting); err != nil {
			t.Error(err)
			return false
		}
		if waiting {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// lockGallery holds a lock on the gallery's row in a transaction of its own
// until the test ends or release is called, and answers its backend.
func lockGallery(t *testing.T, ctx context.Context, database *Database, galleryID string) (int, func()) {
	t.Helper()
	holder, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { _ = holder.Rollback() }) }
	t.Cleanup(release)
	var pid int
	if err := holder.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, database.bind(`SELECT id FROM catalog_galleries WHERE id=? FOR UPDATE`),
		galleryID); err != nil {
		t.Fatal(err)
	}
	return pid, release
}

func requireRepairCursor(t *testing.T, ctx context.Context, database *Database, id, want string) {
	t.Helper()
	cursor, pending, err := database.catalogDataRepairState(ctx, database.sql, id)
	if err != nil || !pending || cursor != want {
		t.Fatalf("repair %s cursor = %q pending %t, %v; want %q, pending", id, cursor, pending, err, want)
	}
}

// A repair batch blocked on a row another writer holds
// gives up at its lock timeout, rolls back and keeps the cursor, so the next
// run resumes and finishes once the row is free. It catches a batch that
// waits on a lock with no bound. One database, about a second; the lock
// timeout is 100 ms.
func TestACatalogDataRepairBatchBlockedOnALockGivesUpAndKeepsItsCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fixture := newPortraitFixture(t, ctx)
	galleryID := fixture.recordLegacyPortraitGallery(t, ctx)
	restartCatalogDataRepair(t, ctx, fixture.database, performerPortraitGalleryRepair)
	setCatalogDataRepairBounds(t, time.Minute, 100*time.Millisecond)
	_, release := lockGallery(t, ctx, fixture.database, galleryID)
	if removed, err := fixture.database.RunPerformerPortraitGalleryCleanup(ctx); !isLockTimeout(err) || removed != 0 {
		t.Fatalf("blocked cleanup removed %d, %v; want a lock timeout", removed, err)
	}
	requireRepairCursor(t, ctx, fixture.database, performerPortraitGalleryRepair, "")
	if _, err := fixture.database.GetCatalogGallery(ctx, fixture.provider.LibraryID, galleryID); err != nil {
		t.Fatalf("the rolled-back batch removed the gallery: %v", err)
	}
	release()
	if removed, err := fixture.database.RunPerformerPortraitGalleryCleanup(ctx); err != nil || removed != 1 {
		t.Fatalf("resumed cleanup removed %d, %v; want the gallery", removed, err)
	}
	if complete, err := fixture.database.CatalogDataRepairComplete(ctx, performerPortraitGalleryRepair); err != nil ||
		!complete {
		t.Fatalf("repair complete = %t, %v", complete, err)
	}
}

// A stop while a batch is blocked waits for at most that
// one bounded batch: the run returns at the batch's deadline even with no lock
// timeout to end the wait, and the cursor stays. The test parks until the
// batch is seen waiting on the held row (pg_blocking_pids), then stops it. It
// catches a batch that ignores the stop and has no deadline. One database,
// about two seconds; the deadline is one second.
func TestStoppingABlockedCatalogDataRepairWaitsForOneBoundedBatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fixture := newPortraitFixture(t, ctx)
	galleryID := fixture.recordLegacyPortraitGallery(t, ctx)
	restartCatalogDataRepair(t, ctx, fixture.database, performerPortraitGalleryRepair)
	setCatalogDataRepairBounds(t, time.Second, time.Hour)
	pid, _ := lockGallery(t, ctx, fixture.database, galleryID)
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := fixture.database.RunPerformerPortraitGalleryCleanup(run)
		done <- err
	}()
	if !waitUntilBlockedBy(t, ctx, fixture.database, pid) {
		t.Fatal("the cleanup batch never waited on the held gallery")
	}
	stop()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the stopped cleanup reported success while its gallery was held")
		}
	case <-ctx.Done():
		t.Fatal("the stopped cleanup did not return after its batch deadline")
	}
	requireRepairCursor(t, ctx, fixture.database, performerPortraitGalleryRepair, "")
}

// Two workers of one repair, from two servers or an
// overlapping tick, never both work from the same cursor. The second batch
// waits on the repair's row while the first holds it (seen through
// pg_blocking_pids from the first batch's seam), then reads the cursor the
// first committed and ranks the next target, so no target is ranked twice and
// the cursor never moves backward. One database, about a second.
func TestASecondCatalogDataRepairWorkerReadsTheFirstWorkersCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fixture := newRankingFixture(t, ctx)
	first, second := fixture.performer(t, ctx, "First"), fixture.performer(t, ctx, "Second")
	fixture.candidate(t, ctx, first, "stashdb", at(0), 400, 600, "")
	fixture.candidate(t, ctx, second, "stashdb", at(0), 400, 600, "")
	if _, err := fixture.database.RunPerformerPortraitGalleryCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	restartCatalogDataRepair(t, ctx, fixture.database, mainImageRankingRepair)
	var mu sync.Mutex
	ranked := []string{}
	secondDone := make(chan error, 1)
	var once sync.Once
	mainImageRankingLockedTarget = func(tx *sql.Tx, locked ArtworkRecipe) {
		mu.Lock()
		ranked = append(ranked, locked.TargetID)
		mu.Unlock()
		once.Do(func() {
			var pid int
			if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				t.Error(err)
				return
			}
			go func() {
				_, _, err := fixture.database.RankMainImagesBatch(ctx, 1)
				secondDone <- err
			}()
			if !waitUntilBlockedBy(t, ctx, fixture.database, pid) {
				t.Error("the second worker did not wait for the first worker's batch")
			}
		})
	}
	t.Cleanup(func() { mainImageRankingLockedTarget = nil })
	if _, _, err := fixture.database.RankMainImagesBatch(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	targets := map[string]string{first.TargetID: "first", second.TargetID: "second"}
	if len(ranked) != 2 || ranked[0] == ranked[1] {
		t.Fatalf("the two workers ranked %v (%v); want each target once", ranked, targets)
	}
	last := first
	if second.TargetID > first.TargetID {
		last = second
	}
	requireRepairCursor(t, ctx, fixture.database, mainImageRankingRepair, mainImageRankingCursor(last))
}
