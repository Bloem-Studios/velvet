package jobs_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// The performer identity backfill is a maintenance operation: Core's recovery
// never launches its runs, so an apply velvet-performer-identity left interrupted, queued again
// when its lease ended, waits for the tool to resume it instead of being run, or failed, by Core.
func TestCoreNeverLaunchesAPerformerIdentityBackfill(t *testing.T) {
	ctx := context.Background()
	database := storagetest.Open(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Identity maintenance"})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(storage.PerformerIdentityBackfillRequest{Mode: storage.PerformerIdentityDryRun})
	job, _, err := database.CreateJob(ctx, storage.CreateJobParams{LibraryID: library.ID, Type: storage.JobTypePerformerIdentityBackfill,
		IdempotencyKey: "maintenance", MaxAttempts: 20, ProgressUnit: "performers", RequestJSON: request})
	if err != nil {
		t.Fatal(err)
	}
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		current, err := database.GetJob(ctx, library.ID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status != storage.JobQueued || current.Attempt != 0 {
			t.Fatalf("job %s, attempt %d; want it left queued for the tool", current.Status, current.Attempt)
		}
	}
}
