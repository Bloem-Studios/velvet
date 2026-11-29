package jobs

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// promotionRaceRepository holds one queued background lookup and reports
// when a worker claims it.
type promotionRaceRepository struct {
	Repository
	mutex   sync.Mutex
	job     storage.Job
	claimed chan struct{}
	once    sync.Once
}

func (repository *promotionRaceRepository) ListQueuedBackgroundSceneLookups(context.Context, string) ([]storage.Job, error) {
	return nil, nil
}

func (repository *promotionRaceRepository) GetJobByIdempotencyKey(context.Context, string, storage.JobType,
	string) (storage.Job, error) {
	return repository.GetJob(context.Background(), "", "")
}

func (repository *promotionRaceRepository) GetJob(context.Context, string, string) (storage.Job, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	return repository.job, nil
}

func (repository *promotionRaceRepository) PromoteQueuedMetadataJob(_ context.Context, _, _ string,
	requestJSON json.RawMessage) (storage.Job, bool, error) {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	repository.job.RequestJSON = requestJSON
	return repository.job, true, nil
}

func (repository *promotionRaceRepository) ClaimJob(context.Context, string, string, time.Duration) (storage.Job, error) {
	repository.once.Do(func() { close(repository.claimed) })
	return storage.Job{}, storage.ErrJobConflict
}

// A lookup raised in the moment between its launch (the job is active) and
// its worker registering for promotion still reaches the interactive lane:
// the wake-up is never lost while the background lane stays full.
func TestPromotionBeforeTheWorkerRunsReachesTheInteractiveLane(t *testing.T) {
	prior := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prior)
	queued := storage.Job{ID: "lookup", LibraryID: "library", Type: storage.JobTypeMetadataProvider,
		Status: storage.JobQueued, RequestJSON: json.RawMessage(
			`{"providerId":"provider","entityId":"scene","actor":"system:metadata-refresh","purpose":"recurring","kind":"scene"}`)}
	repository := &promotionRaceRepository{job: queued, claimed: make(chan struct{})}
	service, err := New(repository)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetMetadataWorkers(1)
	service.metadataWorkers <- struct{}{} // the background lane is full
	// launch marks the job active at once; its worker goroutine has not run.
	service.launch(queued)
	service.sceneOpens.queueing.Lock()
	raised, _, err := service.promoteMetadataJob(context.Background(), queued, nil)
	service.sceneOpens.queueing.Unlock()
	if err != nil || !raised {
		t.Fatalf("raise = %t, %v", raised, err)
	}
	select {
	case <-repository.claimed:
	case <-time.After(2 * time.Second):
		t.Fatalf("the raised lookup never reached a worker: background %d/%d busy, interactive %d/%d busy",
			len(service.metadataWorkers), cap(service.metadataWorkers),
			len(service.interactiveMetadataWorkers), cap(service.interactiveMetadataWorkers))
	}
}
