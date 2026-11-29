package jobs_test

import (
	"context"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// sceneOpenFixture is a Postgres library with one scene and a connected
// timestamp.trade provider whose refresh target the test places.
type sceneOpenFixture struct {
	database   *storage.Database
	service    *jobs.Service
	libraryID  string
	sceneID    string
	providerID string
	blobID     string
	runner     *heldMetadataRunner
}

func newSceneOpenFixture(t *testing.T) sceneOpenFixture {
	t.Helper()
	ctx := context.Background()
	match := newFingerprintMatchFixture(t)
	provider, err := match.database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: match.libraryID, Key: "timestamp.trade", Name: "Timestamp Trade", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTimestampTradePluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://timestamp.trade",
		AllowedFields: []string{"marker_set"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := match.database.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, ContentProfile: storage.MetadataContentProfileAdult}, "operator"); err != nil {
		t.Fatal(err)
	}
	service, err := jobs.New(match.database)
	if err != nil {
		t.Fatal(err)
	}
	runner := &heldMetadataRunner{started: make(chan string, 8), release: make(chan struct{})}
	service.SetMetadataProviderRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	return sceneOpenFixture{database: match.database, service: service, libraryID: match.libraryID,
		sceneID: match.sceneID, providerID: provider.ID, blobID: match.blobID, runner: runner}
}

// placeTarget sets the scene's timestamp.trade target to be due at dueAt.
func (fixture sceneOpenFixture) placeTarget(t *testing.T, dueAt time.Time) {
	t.Helper()
	if err := fixture.database.DeferMetadataProviderRefresh(context.Background(), storage.MetadataProviderRefreshTarget{
		ProviderID: fixture.providerID, LibraryID: fixture.libraryID, EntityID: fixture.sceneID,
		Purpose: "recurring", DueAt: dueAt.UTC()}); err != nil {
		t.Fatal(err)
	}
}

func (fixture sceneOpenFixture) lookupJobs(t *testing.T) []storage.Job {
	t.Helper()
	all, err := fixture.database.ListJobs(context.Background(), storage.ListJobsParams{LibraryID: fixture.libraryID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var result []storage.Job
	for _, job := range all {
		if job.Type == storage.JobTypeMetadataProvider {
			result = append(result, job)
		}
	}
	return result
}

// Opening a scene whose lookup is overdue queues exactly one lookup on the
// interactive lane, which runs even while background admission defers work,
// and advances the target so the backlog does not queue it again.
func TestOpeningAnOverdueSceneQueuesOneInteractiveLookup(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.service.SetBackgroundAdmission(func(context.Context) string {
		return "Background work deferred: memory stall time 60.0% (limit 20.0%)."
	}, 5*time.Millisecond)
	fixture.placeTarget(t, time.Now().Add(-21*24*time.Hour))
	result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("overdue open = %+v, %v; want one queued lookup", result, err)
	}
	select {
	case started := <-fixture.runner.started:
		if started != fixture.sceneID {
			t.Fatalf("looked up %s, want the opened scene", started)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the queued lookup waited for background admission instead of the interactive lane")
	}
	// The same scene opened again, by anyone, queues nothing more.
	for _, account := range []string{"account-a", "account-b"} {
		again, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, account)
		if err != nil || again.Queued != 0 {
			t.Fatalf("second open by %s = %+v, %v", account, again, err)
		}
	}
	if jobs := fixture.lookupJobs(t); len(jobs) != 1 {
		t.Fatalf("lookup jobs = %d, want 1", len(jobs))
	}
	due, err := fixture.database.ListDueSceneLookupTargets(ctx, fixture.sceneID, time.Now())
	if err != nil || len(due) != 0 {
		t.Fatalf("the target stayed due after its lookup was queued: %+v, %v", due, err)
	}
	// A fresh server (no in-memory memory of the open) still finds nothing due.
	restarted, err := jobs.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if fresh, err := restarted.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a"); err != nil || fresh.Queued != 0 {
		t.Fatalf("open after restart = %+v, %v", fresh, err)
	}
}

// A scene whose lookup is not due queues nothing.
func TestOpeningASceneThatIsNotDueQueuesNothing(t *testing.T) {
	fixture := newSceneOpenFixture(t)
	fixture.placeTarget(t, time.Now().Add(24*time.Hour))
	result, err := fixture.service.QueueSceneOpenLookups(context.Background(), fixture.sceneID, "account-a")
	if err != nil || result.Queued != 0 {
		t.Fatalf("not-due open = %+v, %v", result, err)
	}
	if jobs := fixture.lookupJobs(t); len(jobs) != 0 {
		t.Fatalf("a scene that was not due queued %d lookups", len(jobs))
	}
}

// The metadata lookups pause stops lookups on open too, and leaves the
// target due for later.
func TestMetadataLookupsPauseStopsLookupOnOpen(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard",
		MetadataLookupsPaused: true}); err != nil {
		t.Fatal(err)
	}
	result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 0 || result.Skipped != "paused" {
		t.Fatalf("paused open = %+v, %v", result, err)
	}
	if due, err := fixture.database.ListDueSceneLookupTargets(ctx, fixture.sceneID, time.Now()); err != nil || len(due) != 1 {
		t.Fatalf("a paused open moved the target: %+v, %v", due, err)
	}
}

// A held provider's lookup is not queued; it moves to the hold's end.
func TestLookupOnOpenRespectsTheProviderHold(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	if _, err := fixture.database.ExtendMetadataProviderHold(ctx, fixture.providerID, until); err != nil {
		t.Fatal(err)
	}
	result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 0 {
		t.Fatalf("held open = %+v, %v", result, err)
	}
	if jobs := fixture.lookupJobs(t); len(jobs) != 0 {
		t.Fatalf("a held provider got %d lookups", len(jobs))
	}
	due, err := fixture.database.ListDueSceneLookupTargets(ctx, fixture.sceneID, until.Add(time.Second))
	if err != nil || len(due) != 1 || !due[0].DueAt.Equal(until) {
		t.Fatalf("held target = %+v, %v; want due at the hold's end %v", due, err, until)
	}
}
