package scanner

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type switchablePolicy struct {
	mutex  sync.Mutex
	policy storage.ProcessingPolicy
}

func (store *switchablePolicy) GetProcessingPolicy(context.Context) (storage.ProcessingPolicy, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.policy, nil
}

func (store *switchablePolicy) set(policy storage.ProcessingPolicy) {
	store.mutex.Lock()
	store.policy = policy
	store.mutex.Unlock()
}

func unchangedTasks(t *testing.T, count int) <-chan scanTask {
	t.Helper()
	root := t.TempDir()
	tasks := make(chan scanTask, count)
	for index := range count {
		name := filepath.Join(root, "unchanged-"+string(rune('a'+index))+".mp4")
		if err := os.WriteFile(name, []byte("unchanged media"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		tasks <- scanTask{source: storage.LibrarySource{ID: "source", Locator: root}, fullPath: name,
			relativePath: filepath.Base(name), info: info,
			existing: &storage.FileLocation{ID: "location-" + filepath.Base(name), BlobID: "blob", Size: info.Size(),
				ModifiedAt: info.ModTime(), Cataloged: true, CheapFingerprintsCurrent: true}}
	}
	close(tasks)
	return tasks
}

// An incremental rescan of unchanged files is not throttled by hash slots that
// other work holds; it needs no slot.
func TestUnchangedFilesSkipHashAdmissionWhenSlotsAreFull(t *testing.T) {
	control := processing.New(&switchablePolicy{policy: storage.ProcessingPolicy{Mode: "low"}})
	held, err := control.Wait(context.Background(), processing.Hashing, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	service := New(&lifecycleRepository{})
	service.workerCount = 2
	service.SetProcessingController(control)
	results := make(chan scanResult, 8)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	service.startHashWorkers(ctx, "scan", "library", unchangedTasks(t, 6), results, false)
	count := 0
	for result := range results {
		if result.err != nil || !result.unchanged || result.file == nil || result.file.LocationID == "" {
			t.Fatalf("unexpected result %+v", result)
		}
		count++
	}
	if count != 6 || ctx.Err() != nil {
		t.Fatalf("recorded %d of 6 unchanged files (ctx %v) while the only hash slot was held", count, ctx.Err())
	}
}

// The fast path still stops for an administrator pause and resumes after it.
func TestUnchangedFilesWaitForAdministratorPause(t *testing.T) {
	policy := &switchablePolicy{policy: storage.ProcessingPolicy{Paused: true, Mode: "standard"}}
	control := processing.New(policy)
	service := New(&lifecycleRepository{})
	service.workerCount = 1
	service.SetProcessingController(control)
	results := make(chan scanResult, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	service.startHashWorkers(ctx, "scan", "library", unchangedTasks(t, 2), results, false)
	select {
	case result := <-results:
		t.Fatalf("recorded %+v during an administrator pause", result)
	case <-time.After(400 * time.Millisecond):
	}
	policy.set(storage.ProcessingPolicy{Mode: "standard"})
	count := 0
	for range results {
		count++
	}
	if count != 2 || ctx.Err() != nil {
		t.Fatalf("recorded %d of 2 files after unpause (ctx %v)", count, ctx.Err())
	}
}

// Cancellation during a pause leaves the worker without recording anything.
func TestUnchangedFilesStopOnCancellationDuringPause(t *testing.T) {
	control := processing.New(&switchablePolicy{policy: storage.ProcessingPolicy{Paused: true, Mode: "standard"}})
	service := New(&lifecycleRepository{})
	service.workerCount = 1
	service.SetProcessingController(control)
	results := make(chan scanResult, 4)
	ctx, cancel := context.WithCancel(context.Background())
	service.startHashWorkers(ctx, "scan", "library", unchangedTasks(t, 2), results, false)
	time.AfterFunc(100*time.Millisecond, cancel)
	for result := range results {
		t.Fatalf("recorded %+v after cancellation during pause", result)
	}
}

func newFileTasks(t *testing.T, count int) <-chan scanTask {
	t.Helper()
	root := t.TempDir()
	tasks := make(chan scanTask, count)
	for index := range count {
		name := filepath.Join(root, "new-"+string(rune('a'+index))+".mp4")
		if err := os.WriteFile(name, []byte("new media "+string(rune('a'+index))), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		tasks <- scanTask{source: storage.LibrarySource{ID: "source", Locator: root}, fullPath: name,
			relativePath: filepath.Base(name), info: info}
	}
	close(tasks)
	return tasks
}

// A fingerprint and generation backlog that holds every permit it may cannot
// stop newly found files from being hashed: hashing has its own reserved
// permits in standard and high.
func TestNewFilesHashWhileBackgroundBacklogHoldsItsShare(t *testing.T) {
	for _, mode := range []string{"standard", "high"} {
		t.Run(mode, func(t *testing.T) {
			control := processing.New(&switchablePolicy{policy: storage.ProcessingPolicy{Mode: mode}})
			backlog, stopBacklog := context.WithCancel(context.Background())
			var holders sync.WaitGroup
			for _, work := range []processing.Work{processing.Fingerprinting, processing.Generation, processing.Metadata} {
				for range 16 {
					holders.Add(1)
					go func() {
						defer holders.Done()
						if release, err := control.Wait(backlog, work, nil); err == nil {
							<-backlog.Done()
							release()
						}
					}()
				}
			}
			defer func() { stopBacklog(); holders.Wait() }()
			// Let the backlog take everything it is allowed to.
			time.Sleep(50 * time.Millisecond)
			service := New(&lifecycleRepository{})
			service.workerCount = 4
			service.SetProcessingController(control)
			results := make(chan scanResult, 8)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			service.startHashWorkers(ctx, "scan", "library", newFileTasks(t, 6), results, false)
			hashed := 0
			for result := range results {
				if result.err != nil || result.file == nil || result.file.SHA256 == "" || !result.newFile {
					t.Fatalf("unexpected result %+v", result)
				}
				hashed++
			}
			if hashed != 6 || ctx.Err() != nil {
				t.Fatalf("hashed %d of 6 new files under the backlog (ctx %v)", hashed, ctx.Err())
			}
		})
	}
}
