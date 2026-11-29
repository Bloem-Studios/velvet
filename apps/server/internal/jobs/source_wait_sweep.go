package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// sourceWaitSweepInterval is how often the source wait sweep runs after its
// run at startup. Resuming a wait when its
// source is enabled is the fast path; the sweep is the safety net for the
// races that path cannot close, so it bounds how long such a race can leave
// an asset waiting. Five minutes keeps that delay short next to how long an
// administrator takes to notice, while the sweep, one scan of a partial
// index of waiting assets with two indexed probes each, stays negligible.
const sourceWaitSweepInterval = 5 * time.Minute

// sourceWaitSweepBatch is how many waits the sweep reads per page.
const sourceWaitSweepBatch = 200

// sourceWaitSweepPause is how soon a sweep that stopped at its bound (pages
// or its one-minute deadline) with waits left runs again, until they are
// drained.
const sourceWaitSweepPause = time.Second

// sourceWaitSweeper queues again generated assets waiting for a source that
// now have a usable copy on an enabled one (storage.ReconcileSourceWaits).
type sourceWaitSweeper interface {
	ReconcileSourceWaits(context.Context, int) (int, error)
}

// generatedAssetDeferrer returns a leased generated-asset job to the queue
// without spending its attempt (storage.DeferGeneratedAssetJob).
type generatedAssetDeferrer interface {
	DeferGeneratedAssetJob(context.Context, string, string) error
}

// startSourceWaitSweep runs the source wait sweep now and then every
// sourceWaitSweepInterval until ctx ends. What it queues the recovery pass
// launches.
func (service *Service) startSourceWaitSweep(ctx context.Context) {
	sweeper, ok := service.sourceWaits, service.sourceWaits != nil
	if !ok {
		sweeper, ok = service.repository.(sourceWaitSweeper)
	}
	if !ok {
		return
	}
	interval := service.sourceWaitSweepInterval
	if interval <= 0 {
		interval = sourceWaitSweepInterval
	}
	service.waiters.Add(1)
	go func() {
		defer service.waiters.Done()
		// sweep runs once and reports whether it stopped at its bound with
		// waits left, and how many it queued; what it queued is committed.
		sweep := func() (bool, int) {
			sweepCtx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			started := time.Now()
			requeued, err := sweeper.ReconcileSourceWaits(sweepCtx, service.sourceWaitSweepBatch)
			more := errors.Is(err, storage.ErrSourceWaitsRemain) ||
				(ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded))
			switch {
			case err != nil && !more && ctx.Err() == nil:
				slog.Warn("source wait sweep failed", "error", err)
			case requeued > 0:
				slog.Info("source wait sweep queued waiting assets again", "count", requeued, "more", more,
					"duration_ms", time.Since(started).Milliseconds())
			}
			return more, requeued
		}
		// drain sweeps again, a pause after each run, while a run stopped at
		// its bound having queued something; a run that queued nothing (its
		// waits stay locked) waits for the next interval instead of looping.
		drain := func() {
			for {
				if more, requeued := sweep(); !more || requeued == 0 {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(sourceWaitSweepPause):
				}
			}
		}
		drain()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				drain()
			}
		}
	}()
}
