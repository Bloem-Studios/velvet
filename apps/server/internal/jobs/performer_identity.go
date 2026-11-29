package jobs

import (
	"context"
	"log/slog"
	"time"
)

// performerIdentityQueue checks queued performers for duplicates across providers (storage).
type performerIdentityQueue interface {
	ReconcileQueuedPerformerIdentities(context.Context, int) (int, error)
}

// performerIdentityBatch caps the number of checks in a recovery pass. The queue owns
// the timing of individual checks and retries; a batch error backs off the next poll.
const (
	performerIdentityBatch      = 25
	performerIdentityMaxBackoff = 5 * time.Minute
)

// reconcileQueuedPerformerIdentities runs the cross-provider identity check for performers that
// provider applies queued, after those applies committed: on each recovery pass, about
// every five seconds, one bounded batch within a time budget. A failure is logged and backs off,
// doubling up to performerIdentityMaxBackoff, instead of failing the pass or retrying on every one.
func (service *Service) reconcileQueuedPerformerIdentities(ctx context.Context) error {
	queue, ok := service.repository.(performerIdentityQueue)
	if !ok {
		return nil
	}
	service.mutex.Lock()
	waiting := time.Now().Before(service.performerIdentityRetryAt)
	service.mutex.Unlock()
	if waiting {
		return nil
	}
	_, err := queue.ReconcileQueuedPerformerIdentities(ctx, performerIdentityBatch)
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if err != nil && ctx.Err() == nil {
		service.performerIdentityBackoff = min(max(2*service.performerIdentityBackoff, recoveryInterval),
			performerIdentityMaxBackoff)
		service.performerIdentityRetryAt = time.Now().Add(service.performerIdentityBackoff)
		slog.Warn("performer identity check batch failed", "error", err, "retry_in", service.performerIdentityBackoff)
		return nil
	}
	service.performerIdentityBackoff = 0
	return nil
}
