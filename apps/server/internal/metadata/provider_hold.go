package metadata

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// ProviderHolds stores each provider's Provider Hold: the time before which
// Core sends the provider no requests. Storage implements it durably, so a
// hold survives restarts. Extending is atomic and never shortens a hold.
type ProviderHolds interface {
	MetadataProviderHold(context.Context, string) (time.Time, error)
	ExtendMetadataProviderHold(context.Context, string, time.Time) (time.Time, error)
}

// ErrProviderHeld means a provider is held, so a run for it is not queued.
var ErrProviderHeld = errors.New("metadata provider is held")

// ProviderHeldError reports until when a provider is held. It is an
// ErrProviderHeld.
type ProviderHeldError struct{ Until time.Time }

func (err *ProviderHeldError) Error() string {
	return "metadata provider is held until " + err.Until.UTC().Format(time.RFC3339)
}

func (err *ProviderHeldError) Is(target error) bool { return target == ErrProviderHeld }

// maximumProviderHold bounds how long a provider's Retry-After can hold it.
const maximumProviderHold = 365 * 24 * time.Hour

// providerHoldTimeout bounds a hold read or write, which outlives a
// cancelled run so a throttle seen at the end of one is still recorded.
const providerHoldTimeout = 2 * time.Second

// providerHold is the end of the provider's hold, or the zero time. A hold
// that cannot be read does not stop the run: the provider still answers
// with its own throttle.
func (service *Service) providerHold(ctx context.Context, provider storage.MetadataProvider) time.Time {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerHoldTimeout)
	defer cancel()
	until, err := service.holds.MetadataProviderHold(readCtx, provider.ID)
	if err != nil {
		return time.Time{}
	}
	return until
}

// heldUntil reports the hold in force at now, or the zero time.
func (service *Service) heldUntil(ctx context.Context, provider storage.MetadataProvider, now time.Time) time.Time {
	if until := service.providerHold(ctx, provider); now.Before(until) {
		return until
	}
	return time.Time{}
}

// reasonedProviderHolds also records why a hold was set.
type reasonedProviderHolds interface {
	ExtendMetadataProviderHoldBecause(context.Context, string, time.Time, string) (time.Time, error)
}

// holdReason is why a throttle holds the provider: it named how long to wait,
// or it gets the one-minute hold.
func holdReason(namedWait bool) string {
	if namedWait {
		return storage.MetadataProviderHoldRetryAfter
	}
	return storage.MetadataProviderHoldRateLimited
}

// holdProvider extends the provider's hold to until, at most a year out,
// never shortening it, records reason with it, and returns the hold in force.
func (service *Service) holdProvider(ctx context.Context, provider storage.MetadataProvider, until time.Time,
	reason string) time.Time {
	if until.IsZero() {
		return service.providerHold(ctx, provider)
	}
	if limit := time.Now().Add(maximumProviderHold); until.After(limit) {
		until = limit
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), providerHoldTimeout)
	defer cancel()
	var held time.Time
	var err error
	if reasoned, ok := service.holds.(reasonedProviderHolds); ok {
		held, err = reasoned.ExtendMetadataProviderHoldBecause(writeCtx, provider.ID, until, reason)
	} else {
		held, err = service.holds.ExtendMetadataProviderHold(writeCtx, provider.ID, until)
	}
	if err != nil || held.Before(until) {
		return until
	}
	return held
}

// memoryHolds keeps holds in the process for a repository that cannot
// store them, such as a test double.
type memoryHolds struct {
	mu    sync.Mutex
	holds map[string]time.Time
}

func (holds *memoryHolds) MetadataProviderHold(_ context.Context, providerID string) (time.Time, error) {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	return holds.holds[providerID], nil
}

func (holds *memoryHolds) ExtendMetadataProviderHold(_ context.Context, providerID string, until time.Time) (time.Time, error) {
	holds.mu.Lock()
	defer holds.mu.Unlock()
	if until.After(holds.holds[providerID]) {
		holds.holds[providerID] = until
	}
	return holds.holds[providerID], nil
}
