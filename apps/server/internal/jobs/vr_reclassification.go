package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// VR reclassification runs the VR detection rules over a
// library's existing scanner-managed presentations. It is report-first: a
// dry run stores every change the rules would make as a proposal and changes
// nothing, and an apply must name a succeeded dry run of the same library and
// stores only that dry run's proposals, each only while the presentation
// still matches what the dry run saw. Both walk in bounded batches in the
// general lane at background priority: they wait for resource admission and
// a processing pause before every batch, keeping their lease while they wait,
// and stop between batches when cancelled. Each batch commits its checkpoint,
// so a retried run resumes with true totals. An apply changes only
// presentation layout, rendition labels, and projection evidence: never
// fingerprints, bytes, generated assets, or playback sessions.

const (
	// VRReclassificationDryRun reports what would change.
	VRReclassificationDryRun = "dry_run"
	// VRReclassificationApply stores the changes its dry run proposed.
	VRReclassificationApply = "apply"
	// vrReclassificationBatch bounds the presentations one transaction
	// examines; each batch also renews the lease.
	vrReclassificationBatch = 250
	// VRReclassificationSamplesPerRule bounds the example proposals a run's
	// summary carries for each rule; the full list is paged.
	VRReclassificationSamplesPerRule = 100
)

// vrReclassificationPause is the wait between batches, so a long walk yields
// the database to interactive work. A variable so tests can remove it.
var vrReclassificationPause = 25 * time.Millisecond

var (
	// ErrVRReclassificationDryRunRequired reports an apply that does not name
	// a succeeded dry run of the same library.
	ErrVRReclassificationDryRunRequired = errors.New("a succeeded vr reclassification dry run is required")
	// ErrVRReclassificationUnavailable reports a repository that cannot run
	// the reclassification.
	ErrVRReclassificationUnavailable = errors.New("vr reclassification is unavailable")
)

// VRReclassificationRepository is the storage the reclassification needs.
type VRReclassificationRepository interface {
	ProposeVRReclassificationBatch(context.Context, string, string, int) (storage.VRRunProgress, error)
	ApplyVRReclassificationBatch(context.Context, string, string, int) (storage.VRRunProgress, error)
	VRReclassificationProgress(context.Context, string) (storage.VRRunProgress, error)
	ListVRProposals(context.Context, string, string, string, int) ([]storage.VRProposal, string, error)
	VRProposalSamples(context.Context, string, int) ([]storage.VRProposal, error)
	CountVRProposals(context.Context, string) (int64, error)
	CountScannerManagedPresentations(context.Context, string) (int64, error)
	CountUnmanagedScannerPresentations(context.Context, string) (int64, error)
}

// VRReclassificationRequest is a run's durable request.
type VRReclassificationRequest struct {
	Mode        string `json:"mode"`
	DryRunJobID string `json:"dryRunJobId,omitempty"`
}

// VRReclassificationResult is a finished run's durable result: counts only,
// never paths. The proposals, with paths, are read with the report.
type VRReclassificationResult struct {
	Mode     string           `json:"mode"`
	Examined int64            `json:"examined"`
	Changed  int64            `json:"changed"`
	ByRule   map[string]int64 `json:"byRule"`
	Skipped  map[string]int64 `json:"skipped"`
	// Proposals is how many changes the dry run proposed (for an apply,
	// how many its dry run proposed).
	Proposals int64 `json:"proposals"`
}

// VRReclassificationReport is one run with its example proposals.
type VRReclassificationReport struct {
	Job      storage.Job
	Request  VRReclassificationRequest
	Result   *VRReclassificationResult
	Progress storage.VRRunProgress
	Samples  []storage.VRProposal
}

// VRReclassificationStatus is the latest dry run and apply of a library.
type VRReclassificationStatus struct {
	DryRun *storage.Job
	Apply  *storage.Job
}

func (service *Service) vrReclassificationRepository() (VRReclassificationRepository, error) {
	repository, ok := service.repository.(VRReclassificationRepository)
	if !ok {
		return nil, ErrVRReclassificationUnavailable
	}
	return repository, nil
}

// StartVRReclassification starts a dry run or an apply for a library. While
// a run is queued or running in the library it is returned instead, with
// created false. An apply needs dryRunJobID: a succeeded dry run of the same
// library, whose proposals are all it may change.
func (service *Service) StartVRReclassification(ctx context.Context, libraryID, mode,
	dryRunJobID string) (storage.Job, bool, error) {
	repository, err := service.vrReclassificationRepository()
	if err != nil {
		return storage.Job{}, false, err
	}
	request := VRReclassificationRequest{Mode: mode}
	var total int64
	switch mode {
	case VRReclassificationDryRun:
		if total, err = repository.CountScannerManagedPresentations(ctx, libraryID); err != nil {
			return storage.Job{}, false, err
		}
	case VRReclassificationApply:
		dryRun, err := service.repository.GetJob(ctx, libraryID, dryRunJobID)
		if errors.Is(err, storage.ErrJobNotFound) {
			return storage.Job{}, false, ErrVRReclassificationDryRunRequired
		}
		if err != nil {
			return storage.Job{}, false, err
		}
		if dryRun.Type != storage.JobTypeVRReclassification || dryRun.Status != storage.JobSucceeded ||
			VRReclassificationRequestOf(dryRun).Mode != VRReclassificationDryRun {
			return storage.Job{}, false, ErrVRReclassificationDryRunRequired
		}
		request.DryRunJobID = dryRun.ID
		if total, err = repository.CountVRProposals(ctx, dryRun.ID); err != nil {
			return storage.Job{}, false, err
		}
	default:
		return storage.Job{}, false, storage.ErrInvalidJob
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return storage.Job{}, false, err
	}
	return service.admit(func() (storage.Job, bool, error) {
		latest, err := service.latestJob(ctx, libraryID, storage.JobTypeVRReclassification)
		if err != nil {
			return storage.Job{}, false, err
		}
		if latest != nil && activeJobStatus(latest.Status) {
			return *latest, false, nil
		}
		return service.repository.CreateJob(ctx, storage.CreateJobParams{LibraryID: libraryID,
			Type:           storage.JobTypeVRReclassification,
			IdempotencyKey: "vr_reclassification:" + mode + ":" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10),
			MaxAttempts:    defaultMaxRetries, ProgressTotal: total, ProgressUnit: "presentations",
			RequestJSON: encoded})
	})
}

// VRReclassificationStatus returns the library's latest dry run and apply.
func (service *Service) VRReclassificationStatus(ctx context.Context, libraryID string) (VRReclassificationStatus, error) {
	if _, err := service.vrReclassificationRepository(); err != nil {
		return VRReclassificationStatus{}, err
	}
	jobs, err := service.repository.ListJobs(ctx, storage.ListJobsParams{LibraryID: libraryID,
		Type: storage.JobTypeVRReclassification, Limit: 100})
	if err != nil {
		return VRReclassificationStatus{}, err
	}
	var status VRReclassificationStatus
	for index := range jobs {
		switch mode := VRReclassificationRequestOf(jobs[index]).Mode; {
		case mode == VRReclassificationDryRun && status.DryRun == nil:
			status.DryRun = &jobs[index]
		case mode == VRReclassificationApply && status.Apply == nil:
			status.Apply = &jobs[index]
		}
	}
	return status, nil
}

// VRReclassificationReport reads one run, its checkpoint, and up to
// VRReclassificationSamplesPerRule of its proposals per rule (an apply's
// come from its dry run).
func (service *Service) VRReclassificationReport(ctx context.Context, libraryID, runID string) (VRReclassificationReport, error) {
	repository, err := service.vrReclassificationRepository()
	if err != nil {
		return VRReclassificationReport{}, err
	}
	job, err := service.vrReclassificationJob(ctx, libraryID, runID)
	if err != nil {
		return VRReclassificationReport{}, err
	}
	report := VRReclassificationReport{Job: job, Request: VRReclassificationRequestOf(job),
		Result: VRReclassificationResultOf(job)}
	if report.Progress, err = repository.VRReclassificationProgress(ctx, job.ID); err != nil {
		return VRReclassificationReport{}, err
	}
	if report.Samples, err = repository.VRProposalSamples(ctx, vrProposalsJobID(job),
		VRReclassificationSamplesPerRule); err != nil {
		return VRReclassificationReport{}, err
	}
	return report, nil
}

// VRReclassificationProposals pages a run's full proposal list (an apply's
// come from its dry run), optionally of one rule.
func (service *Service) VRReclassificationProposals(ctx context.Context, libraryID, runID, rule, after string,
	limit int) ([]storage.VRProposal, string, error) {
	repository, err := service.vrReclassificationRepository()
	if err != nil {
		return nil, "", err
	}
	job, err := service.vrReclassificationJob(ctx, libraryID, runID)
	if err != nil {
		return nil, "", err
	}
	return repository.ListVRProposals(ctx, vrProposalsJobID(job), rule, after, limit)
}

func vrProposalsJobID(job storage.Job) string {
	if request := VRReclassificationRequestOf(job); request.Mode == VRReclassificationApply {
		return request.DryRunJobID
	}
	return job.ID
}

// CancelVRReclassification asks a queued or running run to stop; it stops
// between batches, and an apply keeps the batches it already committed.
func (service *Service) CancelVRReclassification(ctx context.Context, libraryID, runID string) (storage.Job, error) {
	if _, err := service.vrReclassificationJob(ctx, libraryID, runID); err != nil {
		return storage.Job{}, err
	}
	return service.Cancel(ctx, libraryID, runID)
}

func (service *Service) vrReclassificationJob(ctx context.Context, libraryID, runID string) (storage.Job, error) {
	if _, err := service.vrReclassificationRepository(); err != nil {
		return storage.Job{}, err
	}
	job, err := service.repository.GetJob(ctx, libraryID, runID)
	if err != nil {
		return storage.Job{}, err
	}
	if job.Type != storage.JobTypeVRReclassification {
		return storage.Job{}, storage.ErrJobNotFound
	}
	return job, nil
}

// VRReclassificationRequestOf reads a run's request.
func VRReclassificationRequestOf(job storage.Job) VRReclassificationRequest {
	var request VRReclassificationRequest
	_ = json.Unmarshal(job.RequestJSON, &request)
	return request
}

// VRReclassificationResultOf reads a finished run's result, or nil.
func VRReclassificationResultOf(job storage.Job) *VRReclassificationResult {
	var result VRReclassificationResult
	if len(job.ResultJSON) == 0 || json.Unmarshal(job.ResultJSON, &result) != nil || result.Mode == "" {
		return nil
	}
	return &result
}

func (service *Service) runVRReclassification(ctx context.Context, job storage.Job) *storage.Job {
	repository, repositoryErr := service.vrReclassificationRepository()
	request := VRReclassificationRequestOf(job)
	if repositoryErr != nil || (request.Mode != VRReclassificationDryRun &&
		(request.Mode != VRReclassificationApply || request.DryRunJobID == "")) {
		service.fail(job.ID, "vr_reclassification_unavailable", "The VR reclassification cannot run.")
		return nil
	}
	result, err := service.walkVRReclassification(ctx, repository, job, request)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, storage.ErrJobCancellation) || errors.Is(err, context.Canceled) {
			service.finishCancellationIfRequested(job)
			return nil
		}
		if errors.Is(err, storage.ErrJobLeaseLost) {
			return nil
		}
		service.fail(job.ID, "vr_reclassification_failed", "The VR reclassification could not be completed.")
		return nil
	}
	encoded, _ := json.Marshal(result)
	service.finish(job.ID, storage.FinishJobParams{WorkerID: service.workerID, Status: storage.JobSucceeded,
		Result: encoded})
	return nil
}

func (service *Service) walkVRReclassification(ctx context.Context, repository VRReclassificationRepository,
	job storage.Job, request VRReclassificationRequest) (VRReclassificationResult, error) {
	// A retried attempt resumes from the checkpoint its last committed batch
	// wrote, with that batch's totals.
	progress, err := repository.VRReclassificationProgress(ctx, job.ID)
	if err != nil {
		return VRReclassificationResult{}, err
	}
	for batch := 0; !progress.Done; batch++ {
		if err := ctx.Err(); err != nil {
			return VRReclassificationResult{}, err
		}
		// The run was admitted before its first batch; every later batch
		// waits again, holding its lease, for a pause or resource stall to
		// end.
		if batch > 0 {
			if err := service.awaitVRBatchAdmission(ctx, job); err != nil {
				return VRReclassificationResult{}, err
			}
		}
		if request.Mode == VRReclassificationApply {
			progress, err = repository.ApplyVRReclassificationBatch(ctx, job.ID, request.DryRunJobID,
				vrReclassificationBatch)
		} else {
			progress, err = repository.ProposeVRReclassificationBatch(ctx, job.ID, job.LibraryID,
				vrReclassificationBatch)
		}
		if err != nil {
			return VRReclassificationResult{}, err
		}
		// The heartbeat of a later admission wait reports this progress.
		job.Progress = storage.JobProgress{Current: progress.Examined,
			Total: max(job.Progress.Total, progress.Examined), Unit: "presentations"}
		if _, err := service.repository.UpdateJobProgress(ctx, job.ID, storage.UpdateJobProgressParams{
			WorkerID: service.workerID, Progress: job.Progress}, generatedAssetLeaseDuration); err != nil {
			return VRReclassificationResult{}, err
		}
	}
	result := VRReclassificationResult{Mode: request.Mode, Examined: progress.Examined, Changed: progress.Changed,
		ByRule: progress.ByRule, Skipped: progress.Skipped}
	proposalsJob := job.ID
	if request.Mode == VRReclassificationApply {
		proposalsJob = request.DryRunJobID
	} else {
		// Stash-imported and operator-authored graphs are never changed; the
		// report says how many there are so a library made mostly of them
		// shows.
		unmanaged, err := repository.CountUnmanagedScannerPresentations(ctx, job.LibraryID)
		if err != nil {
			return VRReclassificationResult{}, err
		}
		if unmanaged > 0 {
			result.Skipped["not_scanner_managed"] = unmanaged
		}
	}
	if result.Proposals, err = repository.CountVRProposals(ctx, proposalsJob); err != nil {
		return VRReclassificationResult{}, err
	}
	return result, nil
}

// awaitVRBatchAdmission waits at a batch boundary for background admission
// and a processing pause to allow the next batch, renewing the run's lease
// while it waits. A cancellation recorded meanwhile ends the wait.
func (service *Service) awaitVRBatchAdmission(ctx context.Context, job storage.Job) error {
	if vrReclassificationPause > 0 {
		timer := time.NewTimer(vrReclassificationPause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	waitContext, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	heartbeat := make(chan error, 1)
	go func() {
		heartbeat <- service.renewJobLease(waitContext, cancelWait, job, generatedAssetHeartbeat, "admission")
	}()
	admitted := service.awaitBackgroundAdmission(waitContext, job.ID, false)
	if admitted && service.processingControl != nil {
		release, err := service.processingControl.Wait(waitContext, processing.Gate, func(string) {})
		if err == nil {
			release()
		} else {
			admitted = false
		}
	}
	cancelWait()
	if heartbeatErr := <-heartbeat; heartbeatErr != nil {
		return heartbeatErr
	}
	if !admitted {
		if err := ctx.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	return nil
}

// SortedVRReclassificationCounts lists a count map by key, for stable output.
func SortedVRReclassificationCounts(counts map[string]int64) []VRReclassificationCount {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]VRReclassificationCount, 0, len(keys))
	for _, key := range keys {
		result = append(result, VRReclassificationCount{Name: key, Count: counts[key]})
	}
	return result
}

// VRReclassificationCount is one rule or skip reason and its count.
type VRReclassificationCount struct {
	Name  string
	Count int64
}

// vrReevaluationRepository drains the VR re-evaluation queue: scenes a tag
// edit, Auto Tag, merge, unmerge, repoint, scene combine, scan, or inspection
// queued in its own transaction.
type vrReevaluationRepository interface {
	ReevaluateQueuedVRScenes(context.Context, int) (int, error)
}

// vrReevaluationBatchesPerPass and vrReevaluationBudget bound the queued
// scenes one recovery pass re-evaluates (each batch is its own transaction),
// so abandoned-job recovery and the other schedulers in the pass are never
// held up for long. vrReevaluationSingleBudget is the time a one-scene batch
// may take, past the pass budget. vrReevaluationMaxBackoff bounds the wait
// after failed batches.
const (
	vrReevaluationBatchesPerPass = 10
	vrReevaluationBudget         = 2 * time.Second
	vrReevaluationSingleBudget   = 5 * time.Second
	vrReevaluationMaxBackoff     = 5 * time.Minute
)

// reevaluateQueuedVRScenes re-evaluates queued scenes in batches on each
// recovery pass (about every five seconds), after the change that queued them
// committed, within a time budget. A batch the budget cut off is a normal
// yield, not a failure: the batch size halves, down to one scene, and doubles
// again after each batch that finishes. A one-scene batch gets
// vrReevaluationSingleBudget, so a scene that needs longer than the pass
// budget still finishes. A batch that fails returns its scenes to the back of
// the queue (storage), so a scene that never finishes cannot hold up the
// rest. Any other failure is logged and backs off, doubling up to
// vrReevaluationMaxBackoff, instead of failing the pass or retrying on every
// one.
func (service *Service) reevaluateQueuedVRScenes(ctx context.Context) error {
	repository, ok := service.repository.(vrReevaluationRepository)
	if !ok {
		return nil
	}
	service.mutex.Lock()
	waiting := time.Now().Before(service.vrReevaluationRetryAt)
	size := service.vrReevaluationBatch
	service.mutex.Unlock()
	if waiting {
		return nil
	}
	if size < 1 || size > storage.MaxVRReevaluationBatch {
		size = storage.MaxVRReevaluationBatch
	}
	deadline := time.Now().Add(vrReevaluationBudget)
	defer func() {
		service.mutex.Lock()
		service.vrReevaluationBatch = size
		service.mutex.Unlock()
	}()
	for range vrReevaluationBatchesPerPass {
		budget := deadline
		if size == 1 {
			budget = time.Now().Add(vrReevaluationSingleBudget)
		}
		batchCtx, cancel := context.WithDeadline(ctx, budget)
		taken, err := repository.ReevaluateQueuedVRScenes(batchCtx, size)
		cutOff := batchCtx.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && cutOff {
			if size == 1 {
				slog.Warn("vr re-evaluation of one scene ran out of time; it moved to the back of the queue",
					"budget", vrReevaluationSingleBudget)
			}
			size = max(1, size/2)
			return nil
		}
		if err != nil {
			service.mutex.Lock()
			service.vrReevaluationBackoff = min(max(2*service.vrReevaluationBackoff, recoveryInterval),
				vrReevaluationMaxBackoff)
			service.vrReevaluationRetryAt = time.Now().Add(service.vrReevaluationBackoff)
			backoff := service.vrReevaluationBackoff
			service.mutex.Unlock()
			slog.Warn("vr re-evaluation batch failed", "error", err, "retry_in", backoff)
			return nil
		}
		service.mutex.Lock()
		service.vrReevaluationBackoff = 0
		service.mutex.Unlock()
		size = min(storage.MaxVRReevaluationBatch, 2*size)
		if taken == 0 || !time.Now().Before(deadline) {
			return nil
		}
	}
	return nil
}
