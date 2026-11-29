package inspector

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// countingInspectionRepository counts claims and hands out queued work.
type countingInspectionRepository struct {
	benchmarkInspectionRepository
	claimMutex sync.Mutex
	claims     int
}

func (repository *countingInspectionRepository) DeferInspection(context.Context, string, storage.InspectionDeferral) error {
	return nil
}

func (repository *countingInspectionRepository) ClaimPendingInspection(ctx context.Context) (storage.InspectionWork, error) {
	repository.claimMutex.Lock()
	repository.claims++
	repository.claimMutex.Unlock()
	return repository.benchmarkInspectionRepository.ClaimPendingInspection(ctx)
}

func (repository *countingInspectionRepository) claimCount() int {
	repository.claimMutex.Lock()
	defer repository.claimMutex.Unlock()
	return repository.claims
}

func writeSlowProbe(t *testing.T) (string, string) {
	t.Helper()
	probePath := filepath.Join(t.TempDir(), "ffprobe")
	probe := "#!/bin/sh\nsleep 0.05\nprintf '%s' '{\"format\":{\"format_name\":\"matroska\",\"duration\":\"1\"}}'\n"
	if err := os.WriteFile(probePath, []byte(probe), 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "media.mkv"), []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	return probePath, root
}

// An idle inspector looks for missed work once per poll interval, not once
// per worker.
func TestIdleInspectorPollsOncePerIntervalWhateverItsConcurrency(t *testing.T) {
	probePath, _ := writeSlowProbe(t)
	repository := &countingInspectionRepository{}
	service := New(repository, Config{Path: probePath, Concurrency: 4, Timeout: time.Second,
		PollInterval: 50 * time.Millisecond})
	time.Sleep(525 * time.Millisecond)
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if claims := repository.claimCount(); claims < 5 || claims > 12 {
		t.Fatalf("an idle inspector with 4 workers made %d claims in ten poll intervals", claims)
	}
}

// Work found by a poll, rather than announced by Notify, still reaches every
// worker, and each stored inspection names its blob.
func TestPolledWorkWakesIdleWorkersAndNamesStoredBlobs(t *testing.T) {
	probePath, root := writeSlowProbe(t)
	const concurrency = 3
	works := make([]storage.InspectionWork, 6)
	for index := range works {
		works[index] = storage.InspectionWork{BlobID: "blob-" + string(rune('a'+index)),
			Locations: []storage.InspectionLocation{{SourceRoot: root, RelativePath: "media.mkv"}}}
	}
	repository := &countingInspectionRepository{benchmarkInspectionRepository: benchmarkInspectionRepository{
		queue: works, done: make(chan struct{})}}
	var mutex sync.Mutex
	stored := map[string]bool{}
	service := New(repository, Config{Path: probePath, Concurrency: concurrency, Timeout: time.Second,
		PollInterval: 20 * time.Millisecond})
	service.SetInspectedNotifier(func(blobID string) {
		mutex.Lock()
		stored[blobID] = true
		mutex.Unlock()
	})
	select {
	case <-repository.done:
	case <-time.After(5 * time.Second):
		t.Fatal("polled inspection work never finished")
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	repository.mutex.Lock()
	maxActive := repository.maxActive
	repository.mutex.Unlock()
	if maxActive != concurrency {
		t.Fatalf("polled work reached %d concurrent probes, want %d", maxActive, concurrency)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if len(stored) != len(works) {
		t.Fatalf("notified %d of %d stored inspections: %v", len(stored), len(works), stored)
	}
}
