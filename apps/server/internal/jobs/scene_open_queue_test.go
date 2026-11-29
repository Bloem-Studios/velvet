package jobs_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// fillInteractivePool starts two forced lookups the runner holds, so the
// interactive lane's two workers stay busy and later lookups wait queued.
func (fixture sceneOpenFixture) fillInteractivePool(t *testing.T) {
	t.Helper()
	for _, entity := range []string{"forced-1", "forced-2"} {
		if _, _, err := fixture.service.StartMetadataProvider(context.Background(), fixture.libraryID,
			jobs.StartMetadataProviderParams{ProviderID: fixture.providerID, EntityID: entity, Actor: "admin",
				SearchQuery: "forced", IdempotencyKey: "fill-" + entity}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-fixture.runner.started:
		case <-time.After(3 * time.Second):
			t.Fatal("a forced lookup did not start")
		}
	}
}

// queueBackgroundBacklog writes count queued background scene lookups the
// way the scheduler records them, without launching them.
func (fixture sceneOpenFixture) queueBackgroundBacklog(t *testing.T, count int) {
	t.Helper()
	for index := range count {
		request := fmt.Sprintf(`{"providerId":%q,"entityId":"backlog-%d","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene"}`,
			fixture.providerID, index)
		if _, _, err := fixture.database.CreateJob(context.Background(), storage.CreateJobParams{
			LibraryID: fixture.libraryID, Type: storage.JobTypeMetadataProvider,
			IdempotencyKey: fmt.Sprintf("backlog-%d", index), MaxAttempts: 1, ProgressTotal: 1,
			ProgressUnit: "entity", RequestJSON: []byte(request)}); err != nil {
			t.Fatal(err)
		}
	}
}

// A lookup queued on open waits in its own interactive class: it never counts
// toward the background lane's queue depth, so a burst of opens cannot make
// the backlog look full.
func TestSceneOpenLookupsDoNotCountAsBackgroundDepth(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.fillInteractivePool(t)
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	if result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a"); err != nil || result.Queued != 1 {
		t.Fatalf("open = %+v, %v", result, err)
	}
	for _, people := range []bool{false, true} {
		if depth, err := fixture.database.CountQueuedBackgroundMetadataJobs(ctx, people); err != nil || depth != 0 {
			t.Fatalf("background depth (people %t) = %d, %v; a queued open lookup counted", people, depth, err)
		}
	}
	if queued, err := fixture.database.CountQueuedInteractiveMetadataJobs(ctx); err != nil || queued != 1 {
		t.Fatalf("interactive queue = %d, %v; want the open lookup", queued, err)
	}
}

// The other way round: a background queue at its depth never holds back a
// lookup queued on open, which runs on the interactive lane.
func TestFullBackgroundQueueDoesNotBlockSceneOpenLookups(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.queueBackgroundBacklog(t, 40)
	if depth, err := fixture.database.CountQueuedBackgroundMetadataJobs(ctx, false); err != nil || depth != 40 {
		t.Fatalf("background depth = %d, %v", depth, err)
	}
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	if result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a"); err != nil || result.Queued != 1 {
		t.Fatalf("open behind a full background queue = %+v, %v", result, err)
	}
	select {
	case started := <-fixture.runner.started:
		if started != fixture.sceneID {
			t.Fatalf("started %s, want the opened scene", started)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the open lookup waited behind the background queue")
	}
	if queued, err := fixture.database.CountQueuedInteractiveMetadataJobs(ctx); err != nil || queued != 0 {
		t.Fatalf("interactive queue = %d, %v; the background backlog counted as interactive", queued, err)
	}
}
