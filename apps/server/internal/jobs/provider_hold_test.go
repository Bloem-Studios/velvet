package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// An on-demand run is never deferred, but the throttle it met still holds
// the provider for every later run.
func TestOnDemandRateLimitHoldsTheProvider(t *testing.T) {
	retryAt := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	fixture := newClassificationFixture(t)
	runner := &failingMetadataRunner{err: &metadataservice.RunFailure{Code: "rate_limited",
		Cause: metadataservice.ErrProviderFailed, RetryAt: retryAt}}
	job := runClassifiedJob(t, fixture, runner, "on-demand-hold",
		typedRequest(t, fixture.providerID, fixture.entityID, "admin", ""))
	if job.Status != storage.JobFailed || job.Error.Code != "rate_limited" || len(fixture.database.deferrals()) != 0 {
		t.Fatalf("on-demand throttle = %#v deferrals=%#v", job, fixture.database.deferrals())
	}
	hold, err := fixture.database.MetadataProviderHold(context.Background(), fixture.providerID)
	if err != nil || !hold.Equal(retryAt) {
		t.Fatalf("provider hold = %v, %v; want %v", hold, err, retryAt)
	}
}

// While a provider is held, starting a run queues nothing and says until
// when the provider is held.
func TestStartingARunForAHeldProviderQueuesNothing(t *testing.T) {
	ctx := context.Background()
	fixture := newClassificationFixture(t)
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
	if _, err := fixture.database.ExtendMetadataProviderHold(ctx, fixture.providerID, until); err != nil {
		t.Fatal(err)
	}
	service, err := jobs.New(fixture.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	_, created, err := service.StartMetadataProvider(ctx, fixture.libraryID, jobs.StartMetadataProviderParams{
		ProviderID: fixture.providerID, EntityID: fixture.entityID, Actor: "admin", IdempotencyKey: "held-start"})
	var held *metadataservice.ProviderHeldError
	if created || !errors.Is(err, metadataservice.ErrProviderHeld) || !errors.As(err, &held) || !held.Until.Equal(until) {
		t.Fatalf("held start = created %t err %v", created, err)
	}
	if _, err := fixture.database.GetJobByIdempotencyKey(ctx, fixture.libraryID, storage.JobTypeMetadataProvider,
		"held-start"); !errors.Is(err, storage.ErrJobNotFound) {
		t.Fatalf("a held provider must not get a job: %v", err)
	}
}
