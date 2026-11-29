package jobs_test

import (
	"context"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A background lookup of the scene already waits behind the backlog when the
// scene is opened: the open raises it to the interactive lane, where it runs
// at once although every background worker stays busy.
func TestOpeningASceneRaisesItsQueuedBackgroundLookup(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.service.SetMetadataWorkers(1)
	start := func(entity string) storage.Job {
		t.Helper()
		job, _, err := fixture.service.StartMetadataProvider(ctx, fixture.libraryID, jobs.StartMetadataProviderParams{
			ProviderID: fixture.providerID, EntityID: entity, Actor: "system:metadata-refresh", Background: true,
			IdempotencyKey: "background-" + entity})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	start("occupier")
	select {
	case started := <-fixture.runner.started:
		if started != "occupier" {
			t.Fatalf("started %s, want the occupier", started)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the background worker never started")
	}
	waiting := start(fixture.sceneID)
	fixture.expectNoStart(t, 200*time.Millisecond)
	result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("open = %+v, %v; want the queued background lookup raised", result, err)
	}
	select {
	case started := <-fixture.runner.started:
		if started != fixture.sceneID {
			t.Fatalf("started %s, want the opened scene", started)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the raised lookup stayed behind the busy background worker")
	}
	raised, err := fixture.database.GetJob(ctx, fixture.libraryID, waiting.ID)
	if err != nil || raised.Status != storage.JobRunning {
		t.Fatalf("raised job = %#v, %v", raised, err)
	}
	if jobs := fixture.lookupJobs(t); len(jobs) != 2 {
		t.Fatalf("lookup jobs = %d, want the occupier and the raised one, no duplicate", len(jobs))
	}
}

func (fixture sceneOpenFixture) expectNoStart(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case started := <-fixture.runner.started:
		t.Fatalf("%s started while the background worker was busy", started)
	case <-time.After(within):
	}
}
