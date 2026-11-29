package jobs_test

import (
	"context"
	"testing"
	"time"

	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A throttled run holds the provider and records why: the provider named
// how long to wait, or it gets the minimum hold.
func TestThrottledRunRecordsTheHoldReason(t *testing.T) {
	for _, test := range []struct {
		name    string
		retryAt time.Time
		want    string
	}{
		{"named wait", time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second), storage.MetadataProviderHoldRetryAfter},
		{"no named wait", time.Time{}, storage.MetadataProviderHoldRateLimited},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newClassificationFixture(t)
			runner := &failingMetadataRunner{err: &metadataservice.RunFailure{Code: "rate_limited",
				Cause: metadataservice.ErrProviderFailed, RetryAt: test.retryAt}}
			runClassifiedJob(t, fixture, runner, "hold-reason",
				typedRequest(t, fixture.providerID, fixture.entityID, "system:metadata-refresh", "recurring"))
			reason, _, err := fixture.database.MetadataProviderHoldReason(context.Background(), fixture.providerID)
			if err != nil || reason != test.want {
				t.Fatalf("hold reason = %q, %v; want %q", reason, err, test.want)
			}
		})
	}
}
