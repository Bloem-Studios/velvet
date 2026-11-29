package jobs_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// queueWaitingOpenLookup queues the scene's overdue lookup on open while the
// interactive workers are busy, so it waits, and returns its job.
func (fixture sceneOpenFixture) queueWaitingOpenLookup(t *testing.T) storage.Job {
	t.Helper()
	fixture.fillInteractivePool(t)
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	result, err := fixture.service.QueueSceneOpenLookups(context.Background(), fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("open = %+v, %v", result, err)
	}
	for _, job := range fixture.lookupJobs(t) {
		var request struct {
			EntityID string `json:"entityId"`
		}
		_ = json.Unmarshal(job.RequestJSON, &request)
		if request.EntityID == fixture.sceneID {
			if job.Status != storage.JobQueued {
				t.Fatalf("the open lookup did not wait: %s", job.Status)
			}
			return job
		}
	}
	t.Fatal("the open lookup was not queued")
	return storage.Job{}
}

// releaseInteractivePool lets the two forced lookups finish, so the waiting
// lookup reaches execution.
func (fixture sceneOpenFixture) releaseInteractivePool() {
	fixture.runner.release <- struct{}{}
	fixture.runner.release <- struct{}{}
}

// awaitSkipped waits for job to finish without reaching the provider, with
// outcome.
func (fixture sceneOpenFixture) awaitSkipped(t *testing.T, job storage.Job, outcome string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case started := <-fixture.runner.started:
			t.Fatalf("%s reached the provider; want it skipped as %s", started, outcome)
		default:
		}
		current, err := fixture.database.GetJob(context.Background(), fixture.libraryID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == storage.JobSucceeded || current.Status == storage.JobFailed {
			var result struct {
				Outcome string `json:"outcome"`
			}
			_ = json.Unmarshal(current.ResultJSON, &result)
			if current.Status != storage.JobSucceeded || result.Outcome != outcome {
				t.Fatalf("job ended %s with %s; want succeeded with outcome %s", current.Status, current.ResultJSON, outcome)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the lookup did not finish as %s", outcome)
}

// A lookup queued before an administrator paused metadata lookups does not
// run once paused, and its target is due again for after the pause.
func TestPausedLookupQueuedEarlierDoesNotRun(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	job := fixture.queueWaitingOpenLookup(t)
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard",
		MetadataLookupsPaused: true}); err != nil {
		t.Fatal(err)
	}
	fixture.releaseInteractivePool()
	fixture.awaitSkipped(t, job, "metadata_lookups_paused")
	if due, err := fixture.database.ListDueSceneLookupTargets(ctx, fixture.sceneID, time.Now()); err != nil || len(due) != 1 {
		t.Fatalf("the skipped lookup's target = %+v, %v; want due again", due, err)
	}
}

// A lookup queued before its provider was disabled does not run.
func TestLookupForAProviderDisabledSinceDoesNotRun(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	job := fixture.queueWaitingOpenLookup(t)
	if _, err := fixture.database.UpdateMetadataProviderPolicy(ctx, fixture.providerID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: false, ContentProfile: storage.MetadataContentProfileAdult}, "operator"); err != nil {
		t.Fatal(err)
	}
	fixture.releaseInteractivePool()
	fixture.awaitSkipped(t, job, "provider_disabled")
}

// A lookup queued before its provider was held does not run; its target
// waits for the hold's end.
func TestLookupForAProviderHeldSinceDoesNotRun(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	job := fixture.queueWaitingOpenLookup(t)
	until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	if _, err := fixture.database.ExtendMetadataProviderHold(ctx, fixture.providerID, until); err != nil {
		t.Fatal(err)
	}
	fixture.releaseInteractivePool()
	fixture.awaitSkipped(t, job, "provider_held")
	due, err := fixture.database.ListDueSceneLookupTargets(ctx, fixture.sceneID, until.Add(time.Second))
	if err != nil || len(due) != 1 || !due[0].DueAt.Equal(until) {
		t.Fatalf("held lookup's target = %+v, %v; want due at the hold's end %v", due, err, until)
	}
}
