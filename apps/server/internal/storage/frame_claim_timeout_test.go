package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Every write a queued claim
// makes after its gate is covered by the timeout deferral, not only the
// claim's UPDATE. With an operator's statement_timeout of 1 s and the job
// events table held 2.5 s, the claim's start event times out: the claim is
// rolled back and deferred, and the frame stays queued, never failed.
func TestAClaimWhoseStartEventTimesOutIsDeferred(t *testing.T) {
	ctx := context.Background()
	scene := newCoverScene(t)
	frame := scene.frameCoverJob(t, false)
	reset, err := storage.SetDatabaseStatementTimeoutForTest(scene.database, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer reset()
	released, err := storage.HoldTableForTest(scene.database, "operational_job_events", 2500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	_, claimErr := scene.database.ClaimJob(ctx, frame.ID, "worker", time.Minute)
	<-released
	if !errors.Is(claimErr, storage.ErrClaimDeferred) {
		t.Fatalf("claim whose start event timed out = %v; want it deferred", claimErr)
	}
	queued, err := scene.database.GetJob(ctx, scene.libraryID, frame.ID)
	if err != nil || queued.Status != storage.JobQueued || queued.Attempt != 0 {
		t.Fatalf("job after the start event timed out = %+v, %v; want it queued, no attempt spent", queued, err)
	}
	if deferrals, notBefore, err := storage.JobClaimBackoffForTest(scene.database, frame.ID); err != nil ||
		deferrals != 1 || !notBefore.After(time.Now()) {
		t.Fatalf("backoff after the timed-out start event = %d until %v, %v; want one deferral", deferrals, notBefore, err)
	}
}
