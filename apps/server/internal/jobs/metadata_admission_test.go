package jobs_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// metadataAdmissionFixture is a Postgres-backed jobs service whose processing
// controller the test shares, so it can hold GPU/CPU permits itself.
type metadataAdmissionFixture struct {
	database  *storage.Database
	service   *jobs.Service
	control   *processing.Controller
	libraryID string
	runner    *heldMetadataRunner
}

func newMetadataAdmissionFixture(t *testing.T, policy storage.ProcessingPolicy, workers int) metadataAdmissionFixture {
	t.Helper()
	ctx := context.Background()
	database := openClassificationDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Metadata admission"})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetProcessingPolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	control := processing.New(database)
	service.SetProcessingController(control)
	service.SetMetadataWorkers(workers)
	runner := &heldMetadataRunner{started: make(chan string, 8), release: make(chan struct{})}
	service.SetMetadataProviderRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	return metadataAdmissionFixture{database: database, service: service, control: control,
		libraryID: library.ID, runner: runner}
}

func (fixture metadataAdmissionFixture) startBackground(t *testing.T, entityID string) storage.Job {
	t.Helper()
	job, _, err := fixture.service.StartMetadataProvider(context.Background(), fixture.libraryID,
		jobs.StartMetadataProviderParams{ProviderID: "provider", EntityID: entityID,
			Actor: "system:metadata-refresh", Background: true, IdempotencyKey: "background-" + entityID})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func (fixture metadataAdmissionFixture) expectStarted(t *testing.T, entityID string, within time.Duration) {
	t.Helper()
	select {
	case started := <-fixture.runner.started:
		if started != entityID {
			t.Fatalf("started %s, want %s", started, entityID)
		}
	case <-time.After(within):
		t.Fatalf("background metadata lookup %s did not start", entityID)
	}
}

func (fixture metadataAdmissionFixture) expectNothingStarts(t *testing.T, within time.Duration, why string) {
	t.Helper()
	select {
	case started := <-fixture.runner.started:
		t.Fatalf("%s: lookup %s started", why, started)
	case <-time.After(within):
	}
}

// The GPU/CPU pause no longer stops background metadata lookups.
func TestBackgroundMetadataRunsWhileGPUAndCPUWorkIsPaused(t *testing.T) {
	fixture := newMetadataAdmissionFixture(t, storage.ProcessingPolicy{Paused: true, Mode: "low"}, 2)
	fixture.startBackground(t, "paused")
	fixture.expectStarted(t, "paused", 3*time.Second)
}

// A stalled GPU job holding low mode's single shared permit never holds a
// metadata lookup back.
func TestHeldGenerationPermitDoesNotBlockMetadata(t *testing.T) {
	fixture := newMetadataAdmissionFixture(t, storage.ProcessingPolicy{Mode: "low"}, 2)
	held, err := fixture.control.Wait(context.Background(), processing.Generation, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	fixture.startBackground(t, "while-held")
	fixture.expectStarted(t, "while-held", 3*time.Second)
}

// The metadata lookups pause defers background lookups without claiming them
// and leaves interactive lookups alone; unpausing lets the deferred one run.
func TestMetadataLookupsPauseDefersBackgroundLookups(t *testing.T) {
	ctx := context.Background()
	fixture := newMetadataAdmissionFixture(t,
		storage.ProcessingPolicy{Mode: "standard", MetadataLookupsPaused: true}, 2)
	background := fixture.startBackground(t, "background")
	deadline := time.Now().Add(3 * time.Second)
	for fixture.service.DeferralReason(background.ID) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reason := fixture.service.DeferralReason(background.ID); reason != "Metadata lookups are paused by an administrator." {
		t.Fatalf("deferral reason = %q", reason)
	}
	queued, err := fixture.database.GetJob(ctx, fixture.libraryID, background.ID)
	if err != nil || queued.Status != storage.JobQueued || queued.Attempt != 0 {
		t.Fatalf("paused lookup was claimed: %#v %v", queued, err)
	}
	if _, _, err := fixture.service.StartMetadataProvider(ctx, fixture.libraryID, jobs.StartMetadataProviderParams{
		ProviderID: "provider", EntityID: "interactive", Actor: "admin", SearchQuery: "example",
		IdempotencyKey: "interactive"}); err != nil {
		t.Fatal(err)
	}
	fixture.expectStarted(t, "interactive", 3*time.Second)
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard"}); err != nil {
		t.Fatal(err)
	}
	fixture.expectStarted(t, "background", 3*time.Second)
}

// Memory pressure still defers background lookups, through either pause.
func TestMemoryPressureStillDefersMetadata(t *testing.T) {
	fixture := newMetadataAdmissionFixture(t, storage.ProcessingPolicy{Mode: "standard"}, 2)
	var pressure atomic.Bool
	pressure.Store(true)
	fixture.service.SetBackgroundAdmission(func(context.Context) string {
		if pressure.Load() {
			return "Background work deferred: memory stall time 40.0% (limit 20.0%)."
		}
		return ""
	}, 5*time.Millisecond)
	fixture.startBackground(t, "pressure")
	fixture.expectNothingStarts(t, 300*time.Millisecond, "memory pressure")
	pressure.Store(false)
	fixture.expectStarted(t, "pressure", 3*time.Second)
}

// Background lookups have their own pool, sized by VELVET_METADATA_WORKERS:
// it bounds them whatever the processing mode, so high mode admits no more
// and low mode no fewer.
func TestMetadataWorkersBoundLookupsInsteadOfTheProcessingMode(t *testing.T) {
	for _, mode := range []string{"low", "high"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newMetadataAdmissionFixture(t, storage.ProcessingPolicy{Mode: mode}, 2)
			for _, id := range []string{"first", "second", "third"} {
				fixture.startBackground(t, id)
			}
			seen := map[string]bool{}
			for range 2 {
				select {
				case started := <-fixture.runner.started:
					seen[started] = true
				case <-time.After(3 * time.Second):
					t.Fatalf("%s mode started %d lookups, want the pool's 2", mode, len(seen))
				}
			}
			fixture.expectNothingStarts(t, 200*time.Millisecond, "beyond the metadata pool")
		})
	}
}
