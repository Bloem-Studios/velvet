package jobs

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// discoveryRunRepository records, in order, the discovery runs the scheduler
// records and the targets it clears.
type discoveryRunRepository struct {
	*refreshScheduleRepository
	events []string
}

func (repository *discoveryRunRepository) RecordSceneMetadataDiscoveryRun(_ context.Context, providerID, sceneID,
	jobID string) error {
	repository.events = append(repository.events, "run "+providerID+" "+sceneID+" "+jobID)
	return nil
}

func (repository *discoveryRunRepository) MarkMetadataProviderRefreshScheduled(ctx context.Context,
	target storage.MetadataProviderRefreshTarget, at time.Time) error {
	repository.events = append(repository.events, "cleared "+target.EntityID)
	return repository.refreshScheduleRepository.MarkMetadataProviderRefreshScheduled(ctx, target, at)
}

// A scene's discovery run is recorded with its job before its
// discovery target is cleared, so a frame-grab cover never sees the scene as
// tried while the run is still queued. A recurring refresh records none.
func TestADiscoveryRunIsRecordedBeforeItsTargetIsCleared(t *testing.T) {
	due := time.Now().UTC()
	repository := &discoveryRunRepository{refreshScheduleRepository: &refreshScheduleRepository{
		targets: []storage.MetadataProviderRefreshTarget{
			{ProviderID: "stashdb", LibraryID: "library", EntityID: "scene-a", EntityKind: "scene",
				Purpose: "discovery", DueAt: due},
			{ProviderID: "stashdb", LibraryID: "library", EntityID: "scene-b", EntityKind: "scene",
				Purpose: "recurring", DueAt: due},
		}}}
	service := &Service{repository: repository,
		metadataProvider: &pluginReadinessRunner{ready: map[string]bool{"stashdb": true}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	if len(repository.created) != 2 {
		t.Fatalf("jobs = %v; want both refreshes", repository.created)
	}
	want := []string{"run stashdb scene-a " + repository.created[0], "cleared scene-a", "cleared scene-b"}
	if !slices.Equal(repository.events, want) {
		t.Fatalf("events = %q; want %q", repository.events, want)
	}
}

// deferringRefreshRepository records the discovery targets the scheduler
// defers instead of clearing.
type deferringRefreshRepository struct {
	*refreshScheduleRepository
	deferred []string
}

func (repository *deferringRefreshRepository) DeferMetadataDiscoveryTarget(_ context.Context,
	target storage.MetadataProviderRefreshTarget, until time.Time) error {
	repository.deferred = append(repository.deferred, target.EntityID)
	return nil
}

// A discovery target whose
// provider's plugin is not ready is kept for later, never cleared unsearched,
// so the frame-cover gate does not release a scene its provider never tried.
// A recurring target advances one interval, as before.
func TestADiscoveryTargetWaitsForItsProvidersPlugin(t *testing.T) {
	due := time.Now().UTC()
	repository := &deferringRefreshRepository{refreshScheduleRepository: &refreshScheduleRepository{
		targets: []storage.MetadataProviderRefreshTarget{
			{ProviderID: "missing", LibraryID: "library", EntityID: "scene-a", EntityKind: "scene",
				Purpose: "discovery", DueAt: due},
			{ProviderID: "missing", LibraryID: "library", EntityID: "scene-b", EntityKind: "scene",
				Purpose: "recurring", DueAt: due},
		}}}
	service := &Service{repository: repository, metadataProvider: &pluginReadinessRunner{ready: map[string]bool{}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	if len(repository.created) != 0 {
		t.Fatalf("jobs = %v; want none for a provider without its plugin", repository.created)
	}
	if !slices.Equal(repository.scheduled, []string{"scene-b"}) || !slices.Equal(repository.deferred, []string{"scene-a"}) {
		t.Fatalf("cleared %v, deferred %v; want the discovery target deferred and only the recurring one advanced",
			repository.scheduled, repository.deferred)
	}
}

// conflictingRefreshRepository reports every scheduled run as one an older
// server already queued under the same key.
type conflictingRefreshRepository struct {
	*discoveryRunRepository
}

func (repository *conflictingRefreshRepository) CreateJob(_ context.Context, params storage.CreateJobParams) (storage.Job, bool, error) {
	repository.created = append(repository.created, params.IdempotencyKey)
	return storage.Job{}, false, storage.ErrJobConflict
}

func (repository *conflictingRefreshRepository) GetJobByIdempotencyKey(_ context.Context, _ string, _ storage.JobType,
	key string) (storage.Job, error) {
	return storage.Job{ID: "existing-" + key}, nil
}

// When an older server already
// queued a discovery run under the same key (ErrJobConflict), the run is
// recorded against that job before the target is cleared, so the scene still
// waits for it.
func TestAConflictingDiscoveryRunIsRecordedAgainstTheExistingJob(t *testing.T) {
	due := time.Now().UTC()
	repository := &conflictingRefreshRepository{discoveryRunRepository: &discoveryRunRepository{
		refreshScheduleRepository: &refreshScheduleRepository{targets: []storage.MetadataProviderRefreshTarget{
			{ProviderID: "stashdb", LibraryID: "library", EntityID: "scene-a", EntityKind: "scene",
				Purpose: "discovery", DueAt: due}}}}}
	service := &Service{repository: repository,
		metadataProvider: &pluginReadinessRunner{ready: map[string]bool{"stashdb": true}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	if len(repository.created) != 1 {
		t.Fatalf("jobs = %v", repository.created)
	}
	want := []string{"run stashdb scene-a existing-" + repository.created[0], "cleared scene-a"}
	if !slices.Equal(repository.events, want) {
		t.Fatalf("events = %q; want %q", repository.events, want)
	}
}

// requestCapturingRepository keeps the requests of the jobs it creates.
type requestCapturingRepository struct {
	*discoveryRunRepository
	requests []string
}

func (repository *requestCapturingRepository) CreateJob(ctx context.Context, params storage.CreateJobParams) (storage.Job, bool, error) {
	repository.requests = append(repository.requests, string(params.RequestJSON))
	return repository.discoveryRunRepository.CreateJob(ctx, params)
}

// A lost agent cover's re-pull on a
// recurring target is a run the frame-cover gate waits for: the scheduler
// records it before it clears the target's intent, and (round 3) the job
// carries the intent, so a deferral or an unready plugin writes it back
// (TestARateLimitedRepullKeepsItsHold goes on through a 429 and its retry).
func TestACoverRepullOnARecurringTargetIsRecordedAsARun(t *testing.T) {
	due := time.Now().UTC()
	repository := &requestCapturingRepository{discoveryRunRepository: &discoveryRunRepository{
		refreshScheduleRepository: &refreshScheduleRepository{
			targets: []storage.MetadataProviderRefreshTarget{{ProviderID: "stashdb", LibraryID: "library",
				EntityID: "scene-a", EntityKind: "scene", Purpose: "recurring", CoverRepull: true, DueAt: due}}}}}
	service := &Service{repository: repository,
		metadataProvider: &pluginReadinessRunner{ready: map[string]bool{"stashdb": true}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	if len(repository.created) != 1 {
		t.Fatalf("jobs = %v", repository.created)
	}
	want := []string{"run stashdb scene-a " + repository.created[0], "cleared scene-a"}
	if !slices.Equal(repository.events, want) {
		t.Fatalf("events = %q; want %q", repository.events, want)
	}
	if len(repository.requests) != 1 || !strings.Contains(repository.requests[0], `"coverRepull":true`) {
		t.Fatalf("dispatched requests = %q; want the re-pull intent carried", repository.requests)
	}
}
