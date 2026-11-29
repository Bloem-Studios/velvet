package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// failingOnceRepository fails its first held-refresh deferral or its first
// queued-background read, then behaves like the database.
type failingOnceRepository struct {
	*storage.Database
	failDefer, failList atomic.Bool
}

var errInjected = errors.New("injected database failure")

func (repository *failingOnceRepository) DeferHeldMetadataProviderRefresh(ctx context.Context,
	target storage.MetadataProviderRefreshTarget, now time.Time) (time.Time, bool, error) {
	if repository.failDefer.CompareAndSwap(true, false) {
		return time.Time{}, false, errInjected
	}
	return repository.Database.DeferHeldMetadataProviderRefresh(ctx, target, now)
}

func (repository *failingOnceRepository) ListQueuedBackgroundSceneLookups(ctx context.Context,
	sceneID string) ([]storage.Job, error) {
	if repository.failList.CompareAndSwap(true, false) {
		return nil, errInjected
	}
	return repository.Database.ListQueuedBackgroundSceneLookups(ctx, sceneID)
}

func failingOnceService(t *testing.T, fixture *sceneOpenFixture, repository *failingOnceRepository) *jobs.Service {
	t.Helper()
	service, err := jobs.New(repository)
	if err != nil {
		t.Fatal(err)
	}
	runner := &heldMetadataRunner{started: make(chan string, 8), release: make(chan struct{})}
	service.SetMetadataProviderRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	fixture.service, fixture.runner = service, runner
	return service
}

// An open that fails while deferring a held provider's lookup does not
// leave the scene checked: the next open queues the lookup.
func TestOpenFailingOnAHoldCheckLeavesTheSceneToTheNextOpen(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	repository := &failingOnceRepository{Database: fixture.database}
	repository.failDefer.Store(true)
	service := failingOnceService(t, &fixture, repository)
	fixture.placeTarget(t, time.Now().Add(-time.Hour))
	if _, err := service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a"); !errors.Is(err, errInjected) {
		t.Fatalf("first open = %v, want the injected failure", err)
	}
	result, err := service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("open after the failure = %+v, %v; want the lookup queued, not skipped as recent", result, err)
	}
}

// An open that fails while reading the scene's queued background lookups
// does not leave the scene checked: the next open raises the lookup.
func TestOpenFailingOnTheBacklogReadLeavesTheSceneToTheNextOpen(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	repository := &failingOnceRepository{Database: fixture.database}
	repository.failList.Store(true)
	service := failingOnceService(t, &fixture, repository)
	fixture.placeTarget(t, time.Now().Add(time.Hour))
	background := fmt.Sprintf(`{"providerId":%q,"entityId":%q,"actor":"system:metadata-refresh","purpose":"recurring","kind":"scene"}`,
		fixture.providerID, fixture.sceneID)
	if _, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: fixture.libraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "waiting-background", MaxAttempts: 1,
		RequestJSON: []byte(background)}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a"); !errors.Is(err, errInjected) {
		t.Fatalf("first open = %v, want the injected failure", err)
	}
	result, err := service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("open after the failure = %+v, %v; want the background lookup raised, not skipped as recent", result, err)
	}
}
