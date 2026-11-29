package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The nominal frame rate backfill.
// Inspections completed before the nominal frame rate (FFprobe r_frame_rate)
// was recorded have none, so DeoVR holds their H.264 to a conservative frame
// rate. This low-priority pass probes those files again for that one value,
// immersive renditions first. Before every file it waits while anyone is
// streaming, while background processing is paused (read fresh), and for
// resource admission, then takes a Backfill permit for that file only, so a
// pause, an I/O stall or playback stops it after the file in hand. A failed
// page backs off; a finished walk idles before it looks again.
//
// A probe deferred because its file's mount is not answering is not a
// failure: it records nothing and does not back the pass off. A file the
// on-open lane is probing is not skipped: the pass waits a moment and reads
// on from just before it, so it probes the file itself unless that probe
// recorded a rate. It waits on one file for at
// most nominalFrameRateHeldPolls polls; past that (a probe stuck in the
// kernel, or opens queuing it again and again) it skips the file for this
// walk, and the next walk finds it again (round 14).
const (
	nominalFrameRatePage       = 25
	nominalFrameRateIdle       = 6 * time.Hour
	nominalFrameRateBackoff    = time.Minute
	nominalFrameRateMaxBackoff = time.Hour
	nominalFrameRateAdmission  = "nominal-frame-rate-backfill"
	// nominalFrameRatePoll is how often the pass looks again while paused or
	// while anyone is streaming.
	nominalFrameRatePoll = 2 * time.Second
	// nominalFrameRateHeldPolls is how many polls the pass waits on one file
	// the on-open lane holds before it skips the file for this walk.
	nominalFrameRateHeldPolls = 30
)

// NominalFrameRateProber probes a completed inspection's file for its nominal
// frame rate only (the inspector).
type NominalFrameRateProber interface {
	ProbeNominalFrameRate(context.Context, storage.InspectionWork) (string, error)
}

type nominalFrameRateStore interface {
	ListNominalFrameRateBackfillPage(context.Context, storage.NominalFrameRateBackfillCursor, int) (
		[]storage.InspectionWork, storage.NominalFrameRateBackfillCursor, error)
	SetInspectionNominalFrameRate(context.Context, string, string) error
	NominalFrameRateWork(context.Context, string) (storage.InspectionWork, error)
}

// SetNominalFrameRateProber enables the nominal frame rate backfill. Call it
// before Recover, which starts the pass.
func (service *Service) SetNominalFrameRateProber(prober NominalFrameRateProber) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	service.nominalFrameRateProber = prober
}

// startNominalFrameRateBackfill starts the pass once, with the recovery
// context, when a prober is set and the repository can store its results.
func (service *Service) startNominalFrameRateBackfill(ctx context.Context) {
	service.mutex.Lock()
	prober := service.nominalFrameRateProber
	service.mutex.Unlock()
	store, ok := service.repository.(nominalFrameRateStore)
	if prober == nil || !ok {
		return
	}
	service.waiters.Add(1)
	go func() {
		defer service.waiters.Done()
		service.runNominalFrameRateBackfill(ctx, prober, store)
	}()
}

func (service *Service) runNominalFrameRateBackfill(ctx context.Context, prober NominalFrameRateProber,
	store nominalFrameRateStore) {
	cursor := storage.NominalFrameRateBackfillCursor{}
	backoff := nominalFrameRateBackoff
	heldBlob, heldPolls := "", 0
	for ctx.Err() == nil {
		works, next, err := store.ListNominalFrameRateBackfillPage(ctx, cursor, nominalFrameRatePage)
		failed, held := err != nil, false
		for index, work := range works {
			release, ok := service.awaitNominalFrameRateTurn(ctx)
			if !ok {
				return
			}
			if !service.claimNominalFrameRateProbe(work.BlobID) {
				release()
				if heldBlob != work.BlobID {
					heldBlob, heldPolls = work.BlobID, 0
				}
				if heldPolls++; heldPolls > nominalFrameRateHeldPolls {
					// Held too long: skip it for this walk; the next walk finds it again.
					heldBlob, heldPolls = "", 0
					continue
				}
				// The on-open lane is probing it now: read on from just before it.
				next, held = cursorBeforeWork(cursor, next, works, index), true
				break
			}
			heldBlob, heldPolls = "", 0
			// Read the file again under the claim: the on-open lane may have recorded
			// its rate since this page was listed.
			fresh, err := store.NominalFrameRateWork(ctx, work.BlobID)
			if err != nil {
				service.releaseNominalFrameRateProbe(work.BlobID)
				release()
				if !errors.Is(err, storage.ErrInspectionNotFound) {
					failed = true
				}
				continue
			}
			rate, probeErr := prober.ProbeNominalFrameRate(mediaexec.WithThreadLimit(ctx, mediaexec.BackgroundThreadCap), fresh)
			deferred := probeDeferred(probeErr)
			if probeErr == nil {
				probeErr = store.SetInspectionNominalFrameRate(ctx, work.BlobID, rate)
			}
			service.releaseNominalFrameRateProbe(work.BlobID)
			release()
			if probeErr != nil && !deferred {
				// The file is unreadable now: the next walk tries it again.
				failed = true
			}
		}
		if err != nil {
			slog.Warn("nominal frame rate backfill page failed", "error", err)
		} else {
			cursor = next
		}
		wait := time.Duration(0)
		switch {
		case failed:
			wait, backoff = backoff, min(backoff*2, nominalFrameRateMaxBackoff)
		case held:
			wait = nominalFrameRatePoll
		case next.Phase >= 2:
			// The walk is done; inspections from now on record the rate.
			cursor, wait, backoff = storage.NominalFrameRateBackfillCursor{}, nominalFrameRateIdle, nominalFrameRateBackoff
		default:
			backoff = nominalFrameRateBackoff
		}
		if wait > 0 && !sleepContext(ctx, service.nominalFrameRateWait(wait)) {
			return
		}
	}
}

// cursorBeforeWork is the cursor that reads a page again from works[index]:
// just after the file before it, or where the page itself began.
func cursorBeforeWork(page, next storage.NominalFrameRateBackfillCursor, works []storage.InspectionWork,
	index int) storage.NominalFrameRateBackfillCursor {
	if index > 0 {
		return storage.NominalFrameRateBackfillCursor{Phase: next.Phase, AfterID: works[index-1].BlobID}
	}
	if page.Phase == next.Phase {
		return page
	}
	return storage.NominalFrameRateBackfillCursor{Phase: next.Phase}
}

// awaitNominalFrameRateTurn waits until one more file may be probed, and
// returns the Backfill permit held for that file. Nobody may be streaming
// (the pHash backfill's playback signal), background processing must not be
// paused (read from the store, not the controller's cached policy, so a pause
// made during the previous file is seen at once), resource admission must
// allow background work, and a Backfill permit must be free. After the permit
// it looks once more, so a pause or playback that began meanwhile still wins.
func (service *Service) awaitNominalFrameRateTurn(ctx context.Context) (func(), bool) {
	for ctx.Err() == nil {
		if service.nominalFrameRateMustWait(ctx) {
			if !sleepContext(ctx, service.nominalFrameRateWait(nominalFrameRatePoll)) {
				return nil, false
			}
			continue
		}
		if !service.awaitBackgroundAdmission(ctx, nominalFrameRateAdmission, false) {
			return nil, false
		}
		release, err := service.processingControl.Wait(ctx, processing.Backfill, nil)
		if err != nil {
			return nil, false
		}
		if service.nominalFrameRateMustWait(ctx) {
			release()
			continue
		}
		return release, true
	}
	return nil, false
}

// nominalFrameRateMustWait reports playback, resource pressure (background
// admission refusing now), or a pause read fresh from the store. It is asked
// again once the permit is held, so an I/O stall that began while the pass
// waited for its permit still stops the file.
func (service *Service) nominalFrameRateMustWait(ctx context.Context) bool {
	service.mutex.Lock()
	streaming, admission := service.streamingActive, service.backgroundAdmission
	service.mutex.Unlock()
	if streaming != nil && streaming() {
		return true
	}
	if admission != nil && admission(ctx) != "" {
		return true
	}
	if store, ok := service.repository.(processing.Store); ok {
		policy, err := store.GetProcessingPolicy(ctx)
		return err != nil || policy.Paused
	}
	return false
}

// claimNominalFrameRateProbe claims a blob for one nominal frame rate probe,
// shared by the backfill and the on-open lane. It
// reports false when the other lane holds it.
func (service *Service) claimNominalFrameRateProbe(blobID string) bool {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.nominalFrameRateProbing == nil {
		service.nominalFrameRateProbing = map[string]struct{}{}
	}
	if _, held := service.nominalFrameRateProbing[blobID]; held {
		return false
	}
	service.nominalFrameRateProbing[blobID] = struct{}{}
	return true
}

func (service *Service) releaseNominalFrameRateProbe(blobID string) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	delete(service.nominalFrameRateProbing, blobID)
}

// nominalFrameRateWait is how long the pass waits; tests shorten it.
func (service *Service) nominalFrameRateWait(wait time.Duration) time.Duration {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.nominalFrameRateWaited != nil {
		service.nominalFrameRateWaited(wait)
	}
	if service.nominalFrameRateWaitScale > 0 {
		return time.Duration(float64(wait) * service.nominalFrameRateWaitScale)
	}
	return wait
}

func sleepContext(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
