package jobs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// timingRepository lets a test hold the first interactive job create open,
// or make an open's scheduling step wait until its lookup has finished.
type timingRepository struct {
	*storage.Database
	gate        chan struct{}
	entered     chan struct{}
	once        sync.Once
	awaitFinish bool
	mutex       sync.Mutex
	ids         map[string]string
}

func (repository *timingRepository) CreateJob(ctx context.Context, params storage.CreateJobParams) (storage.Job, bool, error) {
	if repository.gate != nil && strings.Contains(string(params.RequestJSON), `"interactive":true`) {
		repository.once.Do(func() { close(repository.entered) })
		select {
		case <-repository.gate:
		case <-ctx.Done():
			return storage.Job{}, false, ctx.Err()
		}
	}
	job, created, err := repository.Database.CreateJob(ctx, params)
	var request struct {
		EntityID string `json:"entityId"`
	}
	_ = json.Unmarshal(params.RequestJSON, &request)
	repository.mutex.Lock()
	repository.ids[request.EntityID] = job.ID
	repository.mutex.Unlock()
	return job, created, err
}

func (repository *timingRepository) MarkMetadataProviderRefreshScheduled(ctx context.Context,
	target storage.MetadataProviderRefreshTarget, now time.Time) error {
	err := repository.Database.MarkMetadataProviderRefreshScheduled(ctx, target, now)
	if err != nil || !repository.awaitFinish {
		return err
	}
	repository.mutex.Lock()
	id := repository.ids[target.EntityID]
	repository.mutex.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := repository.GetJob(ctx, target.LibraryID, id)
		if err != nil {
			return err
		}
		if job.Status == storage.JobSucceeded {
			time.Sleep(20 * time.Millisecond)
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("the lookup did not finish before scheduling returned")
}

// timedService is a jobs service over repository; fast lookups finish at once.
func timedService(t *testing.T, fixture *sceneOpenFixture, repository *timingRepository, fast bool) *jobs.Service {
	t.Helper()
	service, err := jobs.New(repository)
	if err != nil {
		t.Fatal(err)
	}
	runner := &heldMetadataRunner{started: make(chan string, 100), release: make(chan struct{})}
	if fast {
		close(runner.release)
	}
	service.SetMetadataProviderRunner(runner)
	t.Cleanup(func() {
		if !fast {
			close(runner.release)
		}
		_ = service.Close()
	})
	fixture.service, fixture.runner = service, runner
	if !fast {
		fixture.fillInteractivePool(t)
	}
	return service
}

// Twenty opens from one account at once never queue more than its cap: the
// check and the reservation are one step.
func TestConcurrentOpensFromOneAccountStayWithinItsCap(t *testing.T) {
	fixture := newSceneOpenFixture(t)
	scenes := fixture.addOverdueScenes(t, 20)
	repository := &timingRepository{Database: fixture.database, gate: make(chan struct{}),
		entered: make(chan struct{}), ids: map[string]string{}}
	service := timedService(t, &fixture, repository, false)
	type answer struct {
		result jobs.SceneOpenLookupResult
		err    error
	}
	answers := make(chan answer, len(scenes))
	for _, scene := range scenes {
		go func(id string) {
			result, err := service.QueueSceneOpenLookups(context.Background(), id, "one-account")
			answers <- answer{result, err}
		}(scene)
	}
	<-repository.entered
	// The first create is held while the other opens pass their checks.
	time.Sleep(300 * time.Millisecond)
	close(repository.gate)
	total := 0
	for range scenes {
		answer := <-answers
		if answer.err != nil {
			t.Fatal(answer.err)
		}
		total += answer.result.Queued
	}
	queued, err := fixture.database.CountQueuedInteractiveMetadataJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if total > jobs.SceneOpenAccountLimit || queued > jobs.SceneOpenAccountLimit {
		t.Fatalf("one account queued %d (waiting %d) at once, cap %d", total, queued, jobs.SceneOpenAccountLimit)
	}
}

// Lookups that finish before the open that queued them returns still free
// their account's place, so the account is never locked out.
func TestFastFinishingLookupsFreeTheirAccountsPlace(t *testing.T) {
	fixture := newSceneOpenFixture(t)
	scenes := fixture.addOverdueScenes(t, jobs.SceneOpenAccountLimit+1)
	repository := &timingRepository{Database: fixture.database, awaitFinish: true, ids: map[string]string{}}
	service := timedService(t, &fixture, repository, true)
	for index, scene := range scenes {
		result, err := service.QueueSceneOpenLookups(context.Background(), scene, "one-account")
		if err != nil {
			t.Fatal(err)
		}
		if result.Queued != 1 {
			t.Fatalf("open %d refused after the earlier lookups finished: %+v", index+1, result)
		}
	}
}
