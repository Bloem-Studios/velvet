package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Featured categories: a background recalculation stores a
// library's featured families for every content type; the featured read only
// reads the result. The recovery pass queues a library when it is due
// (storage.FeaturedCategoryRefreshDue: no result, a day old, a curation
// change, or a large catalog change), and an administrator's save queues it
// at once, even while that library's run is going (the run read the older
// curation).
//
// It is a database read job, not media work, so it takes no processing
// permit. One library runs at a time across the service. A queued library
// starts only when background admission allows and playback is not
// streaming, but it never waits holding the slot: it stays queued, a timer
// looks again shortly, and after featuredCategoryMaxDeferral it runs anyway,
// so continuous playback cannot starve the page. Storage reads in bounded
// pages and calls featuredPace between them, with no connection held; while
// playback or pressure lasts the pace waits BusyPause, so a forced run is
// slowed, not stopped. A run that ends with its library still due (a save
// here or on another server during it) or with a stale result is queued once
// more. A recovery pass
// queues at most one due library, so a restart never scans every library at
// once.
//
// Coordination across servers is durable (storage.ClaimFeaturedCategoryRun):
// a short lease by the database's clock, renewed while the run goes, with an
// epoch the snapshot write is fenced by, so a run whose lease lapsed can
// neither publish nor renew. A crashed holder frees the library within one
// lease. It records no operational job: the public job type list is a
// published enum.

const (
	// featuredCategoryCheckInterval bounds how often the recovery pass asks
	// storage whether one library is due.
	featuredCategoryCheckInterval = 10 * time.Minute
	// defaultFeaturedCategoryLease is the lease a run takes and renews every
	// third of it.
	defaultFeaturedCategoryLease = 2 * time.Minute
	// defaultFeaturedCategoryMaxDeferral is the longest a queued library
	// waits for playback or resource pressure to end before it runs anyway.
	defaultFeaturedCategoryMaxDeferral = 30 * time.Minute
	// defaultFeaturedCategoryRetry is how soon a deferred queue looks again.
	defaultFeaturedCategoryRetry = 5 * time.Second
	// defaultFeaturedCategoryBusyPause is how long a run waits between read
	// pages while playback streams or resources are short: it slows down,
	// it does not stop.
	defaultFeaturedCategoryBusyPause = time.Second
)

// featuredCategoryRepository is the storage the recalculation needs.
type featuredCategoryRepository interface {
	ListFeaturedCategoryLibraries(context.Context) ([]string, error)
	FeaturedCategoryRefreshDue(context.Context, string, time.Time) (bool, error)
	ClaimFeaturedCategoryRun(context.Context, string, string, time.Duration) (storage.FeaturedCategoryLease, bool, error)
	RenewFeaturedCategoryRun(context.Context, string, storage.FeaturedCategoryLease, time.Duration) error
	RefreshFeaturedCategories(context.Context, string, storage.FeaturedCategoryLease, storage.FeaturedCategoryPace) error
	FinishFeaturedCategoryRun(context.Context, string, storage.FeaturedCategoryLease, time.Time, string) error
}

// The storage database is the repository the service schedules against.
var _ featuredCategoryRepository = (*storage.Database)(nil)

// featuredCategoryState is the queue, the running library and the due-check
// pacing.
type featuredCategoryState struct {
	mutex   sync.Mutex
	checked map[string]time.Time
	running string
	// queue holds libraries waiting for the slot, oldest first, and
	// deferredSince when each first waited for playback or resources.
	queue         []string
	deferredSince map[string]time.Time
	timing        FeaturedCategoryTiming
	// reran marks a library whose queued run is the one automatic rerun a
	// finished run asked for (still due, or a stale result), so a library
	// that stays due does not loop.
	reran map[string]bool
	// retryArmed is set while a timer will pump a deferred queue again.
	retryArmed bool
	// finished counts completed recalculations, for tests and diagnostics.
	finished int
	// renewTicks starts the ticker that renews a running recalculation's
	// lease, returning its channel and its stop; nil means a real ticker.
	renewTicks func(time.Duration) (<-chan time.Time, func())
}

// SetFeaturedLeaseRenewalForTest replaces the ticker that renews a running
// recalculation's lease, so a test renews by hand instead of racing a short
// lease against the database's clock. Production code never calls it.
func (service *Service) SetFeaturedLeaseRenewalForTest(ticks func(every time.Duration) (<-chan time.Time, func())) {
	service.featured.mutex.Lock()
	defer service.featured.mutex.Unlock()
	service.featured.renewTicks = ticks
}

func realTicker(every time.Duration) (<-chan time.Time, func()) {
	ticker := time.NewTicker(every)
	return ticker.C, ticker.Stop
}

func (state *featuredCategoryState) checkDue(libraryID string, now time.Time) bool {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if state.checked == nil {
		state.checked = map[string]time.Time{}
	}
	if last, ok := state.checked[libraryID]; ok && now.Sub(last) < featuredCategoryCheckInterval {
		return false
	}
	state.checked[libraryID] = now
	return true
}

// FeaturedCategoryTiming tunes the recalculation; a zero field keeps its
// default. Tests shorten them.
type FeaturedCategoryTiming struct {
	// Lease is the run lease, renewed every third of it.
	Lease time.Duration
	// MaxDeferral is the longest a queued library waits for playback or
	// resource pressure before it runs anyway, paced.
	MaxDeferral time.Duration
	// Retry is how soon a deferred queue looks again.
	Retry time.Duration
	// BusyPause is the wait between read pages while busy.
	BusyPause time.Duration
}

func (timing FeaturedCategoryTiming) withDefaults() FeaturedCategoryTiming {
	defaults := FeaturedCategoryTiming{Lease: defaultFeaturedCategoryLease, MaxDeferral: defaultFeaturedCategoryMaxDeferral,
		Retry: defaultFeaturedCategoryRetry, BusyPause: defaultFeaturedCategoryBusyPause}
	if timing.Lease > 0 {
		defaults.Lease = timing.Lease
	}
	if timing.MaxDeferral > 0 {
		defaults.MaxDeferral = timing.MaxDeferral
	}
	if timing.Retry > 0 {
		defaults.Retry = timing.Retry
	}
	if timing.BusyPause > 0 {
		defaults.BusyPause = timing.BusyPause
	}
	return defaults
}

// SetFeaturedCategoryTiming sets the recalculation's timing.
func (service *Service) SetFeaturedCategoryTiming(timing FeaturedCategoryTiming) {
	service.featured.mutex.Lock()
	defer service.featured.mutex.Unlock()
	service.featured.timing = timing
}

// enqueueLocked queues a library unless it is already queued; the caller
// holds the mutex. A running library may be queued again.
func (state *featuredCategoryState) enqueueLocked(libraryID string) bool {
	if slices.Contains(state.queue, libraryID) {
		return false
	}
	state.queue = append(state.queue, libraryID)
	return true
}

// featuredPace runs between a recalculation's read pages: while playback
// streams or resources are short it waits BusyPause, so a forced run still
// makes progress without competing at full speed; otherwise it returns at
// once.
func (service *Service) featuredPace(ctx context.Context) error {
	if service.featuredDeferral() == "" {
		return ctx.Err()
	}
	service.featured.mutex.Lock()
	pause := service.featured.timing.withDefaults().BusyPause
	service.featured.mutex.Unlock()
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// FeaturedCategoryRefreshes reports how many recalculations finished.
func (service *Service) FeaturedCategoryRefreshes() int {
	service.featured.mutex.Lock()
	defer service.featured.mutex.Unlock()
	return service.featured.finished
}

// StartFeaturedCategoryRefresh queues a library's recalculation and starts the
// next queued one if the slot is free. A library already queued is not
// queued twice; a library that is running is queued again, because its run
// may have read the inputs that changed. It reports whether a run started.
func (service *Service) StartFeaturedCategoryRefresh(_ context.Context, libraryID string) (bool, error) {
	repository, ok := service.repository.(featuredCategoryRepository)
	if !ok {
		return false, errors.New("featured categories are unavailable")
	}
	service.featured.mutex.Lock()
	service.featured.enqueueLocked(libraryID)
	service.featured.mutex.Unlock()
	return service.pumpFeaturedCategories(repository)
}

// featuredDeferral says why a queued run should not start now, or "".
func (service *Service) featuredDeferral() string {
	service.mutex.Lock()
	streaming, check := service.streamingActive, service.backgroundAdmission
	service.mutex.Unlock()
	if streaming != nil && streaming() {
		return "playback"
	}
	if check != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return check(ctx)
	}
	return ""
}

// pumpFeaturedCategories starts the first queued library that may run now,
// when no run holds the slot. It never waits: a deferred library stays
// queued until a later pump, and past the longest deferral it runs anyway.
func (service *Service) pumpFeaturedCategories(repository featuredCategoryRepository) (bool, error) {
	service.mutex.Lock()
	stopping := service.stopping
	service.mutex.Unlock()
	if stopping {
		return false, ErrServiceClosed
	}
	deferral := service.featuredDeferral()
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.stopping {
		return false, ErrServiceClosed
	}
	state := &service.featured
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if state.running != "" || len(state.queue) == 0 {
		return false, nil
	}
	if state.deferredSince == nil {
		state.deferredSince = map[string]time.Time{}
	}
	timing := state.timing.withDefaults()
	maxDeferral := timing.MaxDeferral
	now := time.Now()
	start := -1
	for index, libraryID := range state.queue {
		since, waited := state.deferredSince[libraryID]
		if !waited {
			since = now
			state.deferredSince[libraryID] = now
		}
		if deferral == "" || now.Sub(since) >= maxDeferral {
			start = index
			break
		}
	}
	if start < 0 {
		// Look again soon without holding the slot: a timer, not a waiting run.
		if !state.retryArmed {
			retry := timing.Retry
			state.retryArmed = true
			time.AfterFunc(retry, func() {
				state.mutex.Lock()
				state.retryArmed = false
				state.mutex.Unlock()
				_, _ = service.pumpFeaturedCategories(repository)
			})
		}
		return false, nil
	}
	libraryID := state.queue[start]
	state.queue = slices.Delete(state.queue, start, start+1)
	delete(state.deferredSince, libraryID)
	state.running = libraryID
	key := "featured-categories:" + libraryID
	ctx, cancel := context.WithCancel(context.Background())
	service.active[key] = cancel
	service.waiters.Add(1)
	go service.refreshFeaturedCategories(ctx, cancel, repository, key, libraryID, timing.Lease)
	return true, nil
}

func (service *Service) refreshFeaturedCategories(ctx context.Context, cancel context.CancelFunc,
	repository featuredCategoryRepository, key, libraryID string, lease time.Duration) {
	defer service.waiters.Done()
	defer func() {
		cancel()
		service.mutex.Lock()
		delete(service.active, key)
		service.mutex.Unlock()
		service.featured.mutex.Lock()
		service.featured.running = ""
		service.featured.mutex.Unlock()
		_, _ = service.pumpFeaturedCategories(repository)
	}()
	claim, claimed, err := repository.ClaimFeaturedCategoryRun(ctx, libraryID, service.workerID, lease)
	if err != nil || !claimed {
		if err != nil && ctx.Err() == nil {
			slog.Warn("featured categories lease could not be taken", "library_id", libraryID, "error", err)
		}
		// Another server holds the library: look again once its lease could
		// have lapsed, not a whole check interval later.
		service.featured.mutex.Lock()
		if service.featured.checked != nil {
			service.featured.checked[libraryID] = time.Now().Add(lease - featuredCategoryCheckInterval)
		}
		service.featured.mutex.Unlock()
		return
	}
	// Renew every third of the lease; a lost lease cancels the run.
	lost := make(chan struct{})
	renewDone := make(chan struct{})
	service.featured.mutex.Lock()
	renewTicks := service.featured.renewTicks
	service.featured.mutex.Unlock()
	if renewTicks == nil {
		renewTicks = realTicker
	}
	go func() {
		defer close(renewDone)
		ticks, stop := renewTicks(lease / 3)
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				if err := repository.RenewFeaturedCategoryRun(ctx, libraryID, claim, lease); err != nil {
					if ctx.Err() == nil {
						slog.Warn("featured categories lease was lost", "library_id", libraryID, "error", err)
						close(lost)
						cancel()
					}
					return
				}
			}
		}
	}()
	runError, stale := "", false
	if err := repository.RefreshFeaturedCategories(ctx, libraryID, claim, service.featuredPace); err != nil {
		switch {
		case errors.Is(err, storage.ErrFeaturedCategoryRerunNeeded):
			stale = true
			runError = "The recalculation's result was older than the stored one; another run is queued."
		case errors.Is(err, storage.ErrFeaturedCategoryLeaseLost):
			runError = "The recalculation lost its lease to another run and did not publish."
		case ctx.Err() != nil:
			runError = "The recalculation stopped before it finished."
		default:
			runError = err.Error()
			slog.Warn("featured categories could not be recalculated", "library_id", libraryID, "error", err)
		}
	}
	cancel()
	<-renewDone
	select {
	case <-lost:
		if runError == "" {
			runError = "The recalculation lost its lease to another run."
		}
	default:
	}
	// The outcome is recorded even when shutdown cancelled the run; a fenced
	// claim records nothing.
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finishCancel()
	if err := repository.FinishFeaturedCategoryRun(finishCtx, libraryID, claim, time.Now().UTC(), runError); err != nil {
		slog.Warn("featured categories outcome could not be recorded", "library_id", libraryID, "error", err)
	}
	if runError == "" {
		service.featured.mutex.Lock()
		service.featured.finished++
		service.featured.mutex.Unlock()
	}
	// Run once more when the result is stale, or when the library is still
	// due: a curation saved during the run, here or on another server that
	// could not take the lease, is newer than what the run read. One
	// automatic rerun at a time, so a library that stays due cannot loop.
	rerun := stale
	if runError == "" {
		dueCtx, dueCancel := context.WithTimeout(context.Background(), 5*time.Second)
		due, err := repository.FeaturedCategoryRefreshDue(dueCtx, libraryID, time.Now().UTC())
		dueCancel()
		rerun = err == nil && due
	}
	service.featured.mutex.Lock()
	if service.featured.reran == nil {
		service.featured.reran = map[string]bool{}
	}
	if rerun && !service.featured.reran[libraryID] {
		if service.featured.enqueueLocked(libraryID) {
			service.featured.reran[libraryID] = true
		}
	} else if !rerun {
		delete(service.featured.reran, libraryID)
	}
	service.featured.mutex.Unlock()
}

// scheduleDueFeaturedCategories queues at most one due library per pass,
// checking each library at most every featuredCategoryCheckInterval, and
// starts the next queued library when it may run.
func (service *Service) scheduleDueFeaturedCategories(ctx context.Context) error {
	repository, ok := service.repository.(featuredCategoryRepository)
	if !ok {
		return nil
	}
	service.featured.mutex.Lock()
	idle := service.featured.running == "" && len(service.featured.queue) == 0
	service.featured.mutex.Unlock()
	if idle {
		libraries, err := repository.ListFeaturedCategoryLibraries(ctx)
		if err != nil {
			return fmt.Errorf("list libraries for featured categories: %w", err)
		}
		now := time.Now().UTC()
		for _, libraryID := range libraries {
			if !service.featured.checkDue(libraryID, now) {
				continue
			}
			due, err := repository.FeaturedCategoryRefreshDue(ctx, libraryID, now)
			if err != nil {
				return fmt.Errorf("check featured categories: %w", err)
			}
			if due {
				// A save may have queued it while storage was asked.
				service.featured.mutex.Lock()
				service.featured.enqueueLocked(libraryID)
				service.featured.mutex.Unlock()
				break
			}
		}
	}
	if _, err := service.pumpFeaturedCategories(repository); err != nil && !errors.Is(err, ErrServiceClosed) {
		return fmt.Errorf("start featured categories: %w", err)
	}
	return nil
}
