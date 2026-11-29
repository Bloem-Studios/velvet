package metadata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// StudioRefreshStore reads what a forced studio or performer refresh covers:
// the entity and its scenes, and the library's providers.
type StudioRefreshStore interface {
	ListEntityRefreshEntityIDs(context.Context, string, string, storage.CatalogEntityKind) ([]string, error)
	ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error)
}

// QueuedProviderRun is one interactive provider run for one entity.
type QueuedProviderRun struct {
	ProviderID, EntityID, Actor, IdempotencyKey string
}

// ProviderRunQueue queues provider runs as durable jobs. It reports whether
// the run was newly queued; a run with a key it has already queued is not.
// A held provider is refused with ErrProviderHeld.
type ProviderRunQueue interface {
	QueueProviderRun(context.Context, string, QueuedProviderRun) (bool, error)
}

// ErrProviderRunNotQueued wraps the queue's error when a studio refresh
// could not queue one of its runs. Runs queued before it stay queued, and a
// retry within the hour queues only the rest.
var ErrProviderRunNotQueued = errors.New("metadata provider run was not queued")

// StudioRefreshRequest asks for a forced refresh of a studio, or with Kind
// performer of a performer, and its scenes. StudioID names the
// entity either way; an empty Kind is a studio.
type StudioRefreshRequest struct {
	LibraryID, StudioID, Actor string
	Kind                       storage.CatalogEntityKind
}

// StudioRefreshResult counts the providers and entities a studio refresh
// covered and the runs it newly queued.
type StudioRefreshResult struct {
	ProviderCount, EntityCount, Queued int
}

// StudioRefreshes owns forced studio and performer refreshes: which
// providers take part, the hourly idempotency of each run, and the fan-out
// over the entity and its scenes.
type StudioRefreshes struct {
	store StudioRefreshStore
	queue ProviderRunQueue
	now   func() time.Time
}

// NewStudioRefreshes builds forced studio refreshes over store and queue.
func NewStudioRefreshes(store StudioRefreshStore, queue ProviderRunQueue) *StudioRefreshes {
	return &StudioRefreshes{store: store, queue: queue, now: time.Now}
}

// Force queues one run per selected provider for the studio and each of its
// scenes, at most once per provider, entity and UTC hour. A held provider
// is skipped and the others still run.
func (refreshes *StudioRefreshes) Force(ctx context.Context, request StudioRefreshRequest) (StudioRefreshResult, error) {
	kind := request.Kind
	if kind == "" {
		kind = storage.CatalogEntityStudio
	}
	entityIDs, err := refreshes.store.ListEntityRefreshEntityIDs(ctx, request.LibraryID, request.StudioID, kind)
	if err != nil {
		return StudioRefreshResult{}, err
	}
	providers, err := refreshes.store.ListMetadataProviders(ctx, request.LibraryID)
	if err != nil {
		return StudioRefreshResult{}, err
	}
	selected := stashBoxMatchProviders(providers)
	hour := refreshes.now().UTC().Format("2006010215")
	result := StudioRefreshResult{ProviderCount: len(selected), EntityCount: len(entityIDs)}
	for _, entityID := range entityIDs {
		for _, provider := range selected {
			created, err := refreshes.queue.QueueProviderRun(ctx, request.LibraryID, QueuedProviderRun{
				ProviderID: provider.ID, EntityID: entityID, Actor: request.Actor,
				IdempotencyKey: "fs-" + request.StudioID + "-" + provider.ID + "-" + entityID + "-" + hour,
			})
			if errors.Is(err, ErrProviderHeld) {
				continue
			}
			if err != nil {
				return StudioRefreshResult{}, fmt.Errorf("%w: %w", ErrProviderRunNotQueued, err)
			}
			if created {
				result.Queued++
			}
		}
	}
	return result, nil
}
