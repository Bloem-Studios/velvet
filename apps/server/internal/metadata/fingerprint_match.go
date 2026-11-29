package metadata

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// FingerprintMatchStore reads the library's providers for a fingerprint
// match.
type FingerprintMatchStore interface {
	ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error)
}

// FingerprintMatchRequest asks for a stash-box match of each scene once the
// fingerprint job that asked for it is ready.
type FingerprintMatchRequest struct {
	LibraryID, FingerprintJobID string
	SceneIDs                    []string
}

// FingerprintMatches owns the stash-box match that follows a forced scene
// fingerprint: which providers take part, the key of each run, and the
// fan-out over the scenes the fingerprint job was asked to match.
type FingerprintMatches struct {
	store FingerprintMatchStore
	queue ProviderRunQueue
}

// NewFingerprintMatches builds fingerprint matches over store and queue.
func NewFingerprintMatches(store FingerprintMatchStore, queue ProviderRunQueue) *FingerprintMatches {
	return &FingerprintMatches{store: store, queue: queue}
}

// fingerprintMatchActor is the actor of every run a fingerprint match queues.
const fingerprintMatchActor = "fingerprint-match"

// Queue queues one run per selected stash-box provider for each scene, at
// most once per fingerprint job, scene and provider, so queueing the same
// request again queues nothing new. A held provider is skipped. A run that
// cannot be queued does not stop the others; their errors are returned
// together, wrapped in ErrProviderRunNotQueued.
func (matches *FingerprintMatches) Queue(ctx context.Context, request FingerprintMatchRequest) error {
	if len(request.SceneIDs) == 0 {
		return nil
	}
	providers, err := matches.store.ListMetadataProviders(ctx, request.LibraryID)
	if err != nil {
		return err
	}
	selected := stashBoxMatchProviders(providers)
	var failures []error
	for _, sceneID := range request.SceneIDs {
		for _, provider := range selected {
			_, err := matches.queue.QueueProviderRun(ctx, request.LibraryID, QueuedProviderRun{
				ProviderID: provider.ID, EntityID: sceneID, Actor: fingerprintMatchActor,
				IdempotencyKey: "fp-match:" + request.FingerprintJobID + ":" + sceneID + ":" + provider.ID,
			})
			if err != nil && !errors.Is(err, ErrProviderHeld) {
				failures = append(failures, err)
			}
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%w: %w", ErrProviderRunNotQueued, errors.Join(failures...))
	}
	return nil
}

// stashBoxMatchProviders keeps the enabled, outbound stash-box providers,
// one per key: the row with the lowest ID. Studio refreshes and fingerprint
// matches both select with it.
func stashBoxMatchProviders(providers []storage.MetadataProvider) []storage.MetadataProvider {
	ordered := append([]storage.MetadataProvider(nil), providers...)
	sort.Slice(ordered, func(left, right int) bool { return ordered[left].ID < ordered[right].ID })
	selected := make([]storage.MetadataProvider, 0, len(ordered))
	seen := make(map[string]struct{}, len(ordered))
	for _, provider := range ordered {
		if !provider.Enabled || !provider.OutboundEnabled || provider.ClaimAdapter() != storage.MetadataProviderAdapterStashBox {
			continue
		}
		if _, exists := seen[provider.Key]; exists {
			continue
		}
		seen[provider.Key] = struct{}{}
		selected = append(selected, provider)
	}
	return selected
}
