package metadata

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// reasonRecordingHolds keeps holds and the reason each was set for.
type reasonRecordingHolds struct {
	memoryHolds
	mutex   sync.Mutex
	reasons []string
}

func (holds *reasonRecordingHolds) ExtendMetadataProviderHoldBecause(ctx context.Context, providerID string,
	until time.Time, reason string) (time.Time, error) {
	holds.mutex.Lock()
	holds.reasons = append(holds.reasons, reason)
	holds.mutex.Unlock()
	return holds.ExtendMetadataProviderHold(ctx, providerID, until)
}

// The broker's throttle holds the provider with the reason it saw: a named
// Retry-After, or a bare 429.
func TestThrottleHoldsRecordWhyTheProviderIsHeld(t *testing.T) {
	holds := &reasonRecordingHolds{memoryHolds: memoryHolds{holds: map[string]time.Time{}}}
	service := &Service{holds: holds}
	provider := storage.MetadataProvider{ID: "provider"}
	now := time.Now()
	service.holdForThrottle(context.Background(), provider, extensions.MetadataProviderThrottle{
		RateLimited: true, RetryAfter: time.Hour}, now)
	service.holdForThrottle(context.Background(), provider, extensions.MetadataProviderThrottle{RateLimited: true}, now)
	want := []string{storage.MetadataProviderHoldRetryAfter, storage.MetadataProviderHoldRateLimited}
	if len(holds.reasons) != 2 || holds.reasons[0] != want[0] || holds.reasons[1] != want[1] {
		t.Fatalf("hold reasons = %v, want %v", holds.reasons, want)
	}
}
