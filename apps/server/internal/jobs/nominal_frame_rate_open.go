package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Nominal frame rates on open. An H.264
// rendition without a recorded nominal frame rate is fitted conservatively by
// DeoVR, which re-encodes it smaller than it could copy it. The backfill
// records the rate eventually, but it waits while background processing is
// paused and while anyone is streaming; so when Core serves a scene, it also
// queues a one-file probe for each such rendition. The probe is a cheap
// header read on the bounded path resolver; it runs on its own small lane,
// waits only for resource admission (not for the background pause), and never
// holds up the request. Probes are deduplicated per blob and bounded per
// account and overall; a full queue drops the request (the next open asks
// again). The first open is fitted conservatively; once the probe has stored
// the rate, the next one is fitted at it.
//
// A queued probe that probes nothing gives its turn and its shares back:
// one that finds the backfill probing the file,
// and one deferred because the file's mount is not answering. The next open
// then asks again at once, and a dead mount never spends the account's or
// the server's share.
const (
	nominalFrameRateOpenQueue     = 32
	nominalFrameRateOpenWindow    = 10 * time.Minute
	nominalFrameRateOpenAccount   = 30
	nominalFrameRateOpenGlobal    = 300
	nominalFrameRateOpenRetry     = time.Hour
	nominalFrameRateOpenAdmission = "nominal-frame-rate-on-open"
)

// probeDeferred reports a probe that could not run now (its mount is not
// answering, inspector.ProbeDeferredError): it records nothing.
func probeDeferred(err error) bool {
	var temporary interface{ Temporary() bool }
	return errors.As(err, &temporary) && temporary.Temporary()
}

type nominalFrameRateWorkStore interface {
	NominalFrameRateWork(context.Context, string) (storage.InspectionWork, error)
	SetInspectionNominalFrameRate(context.Context, string, string) error
}

// nominalFrameRateOpenRequest is one queued probe: the blob, and the
// account and time its shares were taken at.
type nominalFrameRateOpenRequest struct {
	blobID  string
	account string
	at      time.Time
}

// nominalFrameRateOpen is the on-open probe queue and its bounds.
type nominalFrameRateOpen struct {
	queue     chan nominalFrameRateOpenRequest
	attempted map[string]time.Time   // blob -> when it was last queued
	accounts  map[string][]time.Time // account -> its queued probes in the window
	global    []time.Time
}

// RequestNominalFrameRates asks for one-file nominal frame rate probes of
// blobs Core just served without a recorded nominal rate. It never blocks and
// reports how many it queued.
func (service *Service) RequestNominalFrameRates(account string, blobIDs []string) int {
	now := time.Now()
	service.mutex.Lock()
	defer service.mutex.Unlock()
	open := service.nominalFrameRateOpen
	if open == nil || service.nominalFrameRateProber == nil {
		return 0
	}
	keep := func(times []time.Time) []time.Time {
		kept := times[:0]
		for _, at := range times {
			if now.Sub(at) < nominalFrameRateOpenWindow {
				kept = append(kept, at)
			}
		}
		return kept
	}
	open.global = keep(open.global)
	open.accounts[account] = keep(open.accounts[account])
	queued := 0
	for _, blobID := range blobIDs {
		if at, seen := open.attempted[blobID]; blobID == "" || (seen && now.Sub(at) < nominalFrameRateOpenRetry) {
			continue
		}
		if len(open.global) >= nominalFrameRateOpenGlobal || len(open.accounts[account]) >= nominalFrameRateOpenAccount {
			break
		}
		select {
		case open.queue <- nominalFrameRateOpenRequest{blobID: blobID, account: account, at: now}:
		default:
			return queued // full: the next open asks again
		}
		open.attempted[blobID] = now
		open.global = append(open.global, now)
		open.accounts[account] = append(open.accounts[account], now)
		queued++
	}
	if len(open.accounts[account]) == 0 {
		delete(open.accounts, account)
	}
	for blobID, at := range open.attempted {
		if now.Sub(at) >= nominalFrameRateOpenRetry {
			delete(open.attempted, blobID)
		}
	}
	return queued
}

// startNominalFrameRateOpen starts the on-open probe lane with the recovery
// context, when a prober is set and the repository can serve and store the work.
func (service *Service) startNominalFrameRateOpen(ctx context.Context) {
	store, ok := service.repository.(nominalFrameRateWorkStore)
	service.mutex.Lock()
	prober := service.nominalFrameRateProber
	if prober == nil || !ok || service.nominalFrameRateOpen != nil {
		service.mutex.Unlock()
		return
	}
	open := &nominalFrameRateOpen{queue: make(chan nominalFrameRateOpenRequest, nominalFrameRateOpenQueue),
		attempted: map[string]time.Time{}, accounts: map[string][]time.Time{}}
	service.nominalFrameRateOpen = open
	service.mutex.Unlock()
	service.waiters.Add(1)
	go func() {
		defer service.waiters.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case request := <-open.queue:
				service.probeNominalFrameRateOnOpen(ctx, prober, store, request)
			}
		}
	}()
}

func (service *Service) probeNominalFrameRateOnOpen(ctx context.Context, prober NominalFrameRateProber,
	store nominalFrameRateWorkStore, request nominalFrameRateOpenRequest) {
	blobID := request.blobID
	work, err := store.NominalFrameRateWork(ctx, blobID)
	if errors.Is(err, storage.ErrInspectionNotFound) {
		return // recorded meanwhile, or never inspected
	}
	if err != nil {
		// Nothing was probed: the next open asks again.
		slog.Warn("nominal frame rate on open could not be read", "error", err)
		service.giveBackNominalFrameRateOpen(request)
		return
	}
	// Resource admission only: the background pause does not hold this one-file read.
	if !service.awaitBackgroundAdmission(ctx, nominalFrameRateOpenAdmission, false) {
		return
	}
	if !service.claimNominalFrameRateProbe(blobID) {
		// The backfill is probing it now. If that records nothing, the next open asks again.
		service.giveBackNominalFrameRateOpen(request)
		return
	}
	defer service.releaseNominalFrameRateProbe(blobID)
	// Read the file again under the claim: the backfill may have recorded its
	// rate meanwhile.
	if work, err = store.NominalFrameRateWork(ctx, blobID); err != nil {
		service.giveBackNominalFrameRateOpen(request)
		return
	}
	rate, err := prober.ProbeNominalFrameRate(ctx, work)
	if probeDeferred(err) {
		// The mount is not answering: nothing is recorded, and the next open asks again.
		service.giveBackNominalFrameRateOpen(request)
		return
	}
	if err == nil {
		err = store.SetInspectionNominalFrameRate(ctx, blobID, rate)
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("nominal frame rate on open failed", "error", err)
	}
}

// giveBackNominalFrameRateOpen undoes a queued probe that probed nothing: the
// blob may be asked for again at once, and the account's and the server's
// share it took are given back.
func (service *Service) giveBackNominalFrameRateOpen(request nominalFrameRateOpenRequest) {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	open := service.nominalFrameRateOpen
	if open == nil {
		return
	}
	if at, ok := open.attempted[request.blobID]; ok && at.Equal(request.at) {
		delete(open.attempted, request.blobID)
	}
	open.global = withoutOneTime(open.global, request.at)
	if times := withoutOneTime(open.accounts[request.account], request.at); len(times) == 0 {
		delete(open.accounts, request.account)
	} else {
		open.accounts[request.account] = times
	}
}

// withoutOneTime is times without one entry equal to at.
func withoutOneTime(times []time.Time, at time.Time) []time.Time {
	for index, each := range times {
		if each.Equal(at) {
			return append(times[:index:index], times[index+1:]...)
		}
	}
	return times
}
