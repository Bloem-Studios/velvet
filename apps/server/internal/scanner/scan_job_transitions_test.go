package scanner

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// countSharedJobWrites installs a trigger that records every operational_jobs
// row update, so a scan's job SQL can be bounded by its event count.
func countSharedJobWrites(t *testing.T, fixture scanDatabase) func(jobID string) int {
	t.Helper()
	fixture.mutate(t, `CREATE TABLE test_job_writes (job_id TEXT NOT NULL)`)
	fixture.mutate(t, `CREATE FUNCTION test_count_job_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN INSERT INTO test_job_writes (job_id) VALUES (NEW.id); RETURN NEW; END $$`)
	fixture.mutate(t, `CREATE TRIGGER test_count_job_write AFTER UPDATE ON operational_jobs
		FOR EACH ROW EXECUTE FUNCTION test_count_job_write()`)
	return func(jobID string) int {
		return fixture.count(t, `SELECT COUNT(*) FROM test_job_writes WHERE job_id=?`, jobID)
	}
}

// requireSharedScanAgreement checks that a finished scan's shared job reports
// the same outcome, that its events run queued, started, one progress event per
// publication, then the terminal event, and that each event cost exactly one
// status write and one sequence write.
func requireSharedScanAgreement(t *testing.T, fixture scanDatabase, label string, scan storage.ScanJob,
	progress int, writes int) {
	t.Helper()
	ctx := context.Background()
	shared, err := fixture.db.GetJob(ctx, scan.LibraryID, scan.ID)
	if err != nil {
		t.Fatal(err)
	}
	terminal := map[storage.ScanJobStatus]storage.JobStatus{storage.ScanJobCompleted: storage.JobSucceeded,
		storage.ScanJobCancelled: storage.JobCancelled, storage.ScanJobFailed: storage.JobFailed}[scan.Status]
	if shared.Status != terminal || shared.CompletedAt == nil || shared.LeaseOwner != "" ||
		shared.Progress != (storage.JobProgress{Current: scan.Counters.ObservedFiles, Unit: "files"}) {
		t.Fatalf("%s: shared job %#v disagrees with scan %#v", label, shared, scan)
	}
	events, err := fixture.db.ListJobEvents(ctx, scan.LibraryID, scan.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 3 || events[0].Type != "queued" || events[1].Type != "started" ||
		events[len(events)-1].Type != string(terminal) || events[len(events)-1].Status != terminal {
		t.Fatalf("%s: shared events %#v", label, events)
	}
	middle := events[2 : len(events)-1]
	progressEvents := 0
	cancelling := false
	for _, event := range middle {
		switch event.Type {
		case "progress":
			progressEvents++
		case "cancellation_requested":
			cancelling = true
		default:
			t.Fatalf("%s: unexpected shared event %#v", label, event)
		}
		// Once cancellation is requested the shared job stays cancelling.
		if want := map[bool]storage.JobStatus{false: storage.JobRunning, true: storage.JobCancelling}[cancelling]; event.Status != want {
			t.Fatalf("%s: shared event %#v, want status %s", label, event, want)
		}
	}
	if cancelling && shared.CancellationRequestedAt == nil {
		t.Fatalf("%s: shared job does not record its cancellation request: %#v", label, shared)
	}
	if progressEvents != progress {
		t.Fatalf("%s: %d progress events for %d publications", label, progressEvents, progress)
	}
	// The queued event lands with job creation as a sequence write only;
	// every later event is one status write and one sequence write.
	if want := 2*len(events) - 1; writes != want {
		t.Fatalf("%s: %d shared job writes for %d events, want %d", label, writes, len(events), want)
	}
}

func TestScanLifecyclesKeepTheSharedJobInAgreement(t *testing.T) {
	withScanDatabase(t, func(t *testing.T, fixture scanDatabase) {
		ctx := context.Background()
		files := map[string]string{}
		for index := range 12 {
			files["Scenes/clip-"+strconv.Itoa(index)+".mp4"] = "clip bytes " + strconv.Itoa(index)
		}
		library := createScanLibrary(t, fixture, files)
		writes := countSharedJobWrites(t, fixture)
		repository := &progressCountingRepository{Database: fixture.db}
		scanner := newCountingScanner(repository)
		scanner.batchSize = 2
		scanner.discoveryBatchSize = 2

		for _, phase := range []string{"full", "incremental"} {
			before := repository.count()
			scan := runScanToEnd(t, scanner.Service, library.id)
			requireSharedScanAgreement(t, fixture, phase, scan, repository.count()-before, writes(scan.ID))
			if phase == "full" {
				inspectAll(t, fixture.db)
			}
		}
		if err := scanner.Close(); err != nil {
			t.Fatal(err)
		}

		// A scan cancelled while hashing, then resumed by the next scan.
		writeScanFile(t, library.root, "Scenes/zeta.mp4", "zeta video bytes")
		blockedRepository := &progressCountingRepository{Database: fixture.db}
		blocked := New(blockedRepository)
		blocked.workerCount = 1
		blocked.batchSize = 1
		blocked.discoveryBatchSize = 1
		blocked.checkpointInterval = 20 * time.Millisecond
		hashEntered := make(chan struct{})
		var entered sync.Once
		blocked.hashFile = func(ctx context.Context, scanID, libraryID string, task scanTask) (*storage.ObservedFile, error) {
			entered.Do(func() { close(hashEntered) })
			<-ctx.Done()
			return nil, ctx.Err()
		}
		job, created, err := blocked.Start(ctx, library.id)
		if err != nil || !created {
			t.Fatalf("start scan: %#v %v", job, err)
		}
		select {
		case <-hashEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("new file was not reached")
		}
		if _, err := blocked.Cancel(ctx, library.id, job.ID); err != nil {
			t.Fatal(err)
		}
		if err := blocked.Close(); err != nil {
			t.Fatal(err)
		}
		cancelled, err := fixture.db.GetScanJob(ctx, library.id, job.ID)
		if err != nil || cancelled.Status != storage.ScanJobCancelled {
			t.Fatalf("cancelled scan = %#v %v", cancelled, err)
		}
		requireSharedScanAgreement(t, fixture, "cancelled", cancelled, blockedRepository.count(), writes(job.ID))

		resumedRepository := &progressCountingRepository{Database: fixture.db}
		resumed := newCountingScanner(resumedRepository)
		defer resumed.Close()
		next := runScanToEnd(t, resumed.Service, library.id)
		requireSharedScanAgreement(t, fixture, "resumed", next, resumedRepository.count(), writes(next.ID))
		if next.Counters.ObservedFiles != 13 {
			t.Fatalf("resumed scan counters: %+v", next.Counters)
		}
	})
}
