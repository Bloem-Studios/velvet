package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestCloseDoesNotReplayTerminalWorkAfterLeaseOwnershipWasLost(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Retired worker"})
	if err != nil {
		t.Fatal(err)
	}
	job, _, err := database.CreateJob(ctx, storage.CreateJobParams{LibraryID: library.ID, Type: storage.JobTypeSyntheticMedia, IdempotencyKey: "retired", MaxAttempts: 3})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := database.ClaimJob(ctx, job.ID, service.workerID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.RecoverAbandonedJobs(ctx, claimed.LeaseExpiresAt.Add(time.Second), 10); err != nil {
		t.Fatal(err)
	}
	replacement, err := database.ClaimJob(ctx, job.ID, "replacement", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// This is the old runner's terminal callback after recovery transferred work.
	service.fail(job.ID, "old_failure", "The retired worker failed.")
	if err := service.Close(); err != nil {
		t.Fatalf("close retried a terminal result it no longer owns: %v", err)
	}
	current, err := database.GetJob(ctx, library.ID, job.ID)
	if err != nil || current.Status != storage.JobRunning || current.LeaseOwner != replacement.LeaseOwner || current.Attempt != replacement.Attempt {
		t.Fatalf("retired cleanup changed replacement: %#v, %v", current, err)
	}
}
