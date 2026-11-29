package storage_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The drain pass's session lock never outlives the pass, and writers wait a
// bounded time for it, on PostgreSQL: they need
// VELVET_TEST_POSTGRES_DSN or VELVET_TEST_POSTGRES_ADMIN_DSN.

// vrLayoutLockKey is storage's VR layout advisory lock key ("VRLA").
const vrLayoutLockKey = 0x56524c41

// heldVRLayoutLocks counts the VR layout advisory locks held in this
// database, by any session.
func heldVRLayoutLocks(t *testing.T, database *storage.Database) int {
	t.Helper()
	var held int
	if err := database.QueryRowForTest(context.Background(), `SELECT COUNT(*) FROM pg_locks
		WHERE locktype = 'advisory' AND granted AND objid = ?
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`,
		[]any{vrLayoutLockKey}, &held); err != nil {
		t.Fatal(err)
	}
	return held
}

// grantAgain takes the VR layout lock a second time on the pass's session.
func grantAgain(conn *sql.Conn) error {
	var granted bool
	if err := conn.QueryRowContext(context.Background(),
		`SELECT pg_try_advisory_lock(1448234049)`).Scan(&granted); err != nil {
		return err
	}
	if !granted {
		return errors.New("the pass's own session could not take its lock again")
	}
	return nil
}

// A pass that fails after its lock was granted (twice on its session)
// releases every grant before its connection goes back to the pool, and a
// writer on another connection proceeds at once; a pass that succeeds after
// two grants leaves none either.
func TestVRDrainPassNeverLeaksItsLock(t *testing.T) {
	for _, failing := range []bool{true, false} {
		name := "succeeding pass"
		if failing {
			name = "failing pass"
		}
		t.Run(name, func(t *testing.T) {
			database := openVRDatabase(t)
			ctx := context.Background()
			library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "VR lock leak"})
			if err != nil {
				t.Fatal(err)
			}
			source := createVRSource(t, database, library.ID, "scenes", false)
			scanned := scanVRFixtures(t, database, library.ID, source.ID,
				vrFixture{path: "scene.mp4", width: 5760, height: 2880})["scene.mp4"]
			if err := database.QueueVRReevaluationForTest(ctx, scanned.sceneID); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("failed after the grant")
			restore := storage.SetVRDrainPassAfterGrantForTest(func(conn *sql.Conn) error {
				if err := grantAgain(conn); err != nil {
					return err
				}
				if failing {
					return failure
				}
				return nil
			})
			_, err = database.ReevaluateQueuedVRScenes(ctx, 1)
			restore()
			if failing != errors.Is(err, failure) || (!failing && err != nil) {
				t.Fatalf("pass = %v", err)
			}
			if held := heldVRLayoutLocks(t, database); held != 0 {
				t.Fatalf("%d VR layout locks held after the pass", held)
			}
			defer storage.SetVRWriterLockTimeoutForTest("1s")()
			correctToFisheye(t, database, library.ID, scanned.presentationID)
		})
	}
}

// A writer waits a bounded time for the VR layout lock and then answers
// ErrVRLayoutBusy, so a lock that is held too long cannot block it for ever.
func TestVRWriterWaitIsBounded(t *testing.T) {
	database := openVRDatabase(t)
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "VR writer wait"})
	if err != nil {
		t.Fatal(err)
	}
	source := createVRSource(t, database, library.ID, "scenes", false)
	scanned := scanVRFixtures(t, database, library.ID, source.ID,
		vrFixture{path: "scene.mp4", width: 5760, height: 2880})["scene.mp4"]
	if err := database.QueueVRReevaluationForTest(ctx, scanned.sceneID); err != nil {
		t.Fatal(err)
	}
	defer storage.SetVRWriterLockTimeoutForTest("500ms")()
	expected := expectationFor(t, database, scanned.presentationID)
	var writeErr error
	restore := storage.SetVRDrainPassAfterGrantForTest(func(*sql.Conn) error {
		started := time.Now()
		_, writeErr = database.SetPresentationProjection(ctx, library.ID, scanned.presentationID,
			storage.PresentationProjectionOverride{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono"}, expected)
		if elapsed := time.Since(started); elapsed > 3*time.Second {
			t.Errorf("the writer waited %s", elapsed)
		}
		return nil
	})
	if _, err := database.ReevaluateQueuedVRScenes(ctx, 1); err != nil {
		t.Fatal(err)
	}
	restore()
	if !errors.Is(writeErr, storage.ErrVRLayoutBusy) {
		t.Fatalf("writer during a pass = %v", writeErr)
	}
}
