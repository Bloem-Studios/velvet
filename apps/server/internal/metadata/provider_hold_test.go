package metadata_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// holdingRepository keeps Provider Holds the way storage does: durably,
// outside any one Service, and only ever extended.
type holdingRepository struct {
	*providerRepositoryStub
	mu    sync.Mutex
	holds map[string]time.Time
}

func (repository *holdingRepository) MetadataProviderHold(_ context.Context, providerID string) (time.Time, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.holds[providerID], nil
}

func (repository *holdingRepository) ExtendMetadataProviderHold(_ context.Context, providerID string,
	until time.Time) (time.Time, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if until.After(repository.holds[providerID]) {
		repository.holds[providerID] = until
	}
	return repository.holds[providerID], nil
}

func TestPluginProviderHoldSurvivesAServiceRestart(t *testing.T) {
	repository := &holdingRepository{providerRepositoryStub: pluginRepository(), holds: map[string]time.Time{}}
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeFailed,
		Failure: &extensions.MetadataFetchFailure{Code: "rate_limited", RetryAfterSeconds: 600}}
	first := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	if _, err := first.Run(context.Background(), "provider-1", "scene-1", "operator-1"); !hasFailureCode(err, "rate_limited") {
		t.Fatalf("first run: %v", err)
	}
	hold := repository.holds["provider-1"]
	if hold.Before(time.Now().Add(590 * time.Second)) {
		t.Fatalf("the plugin's Retry-After was not stored as the hold: %v", hold)
	}
	// A new Service is a restarted server: it has no memory of the throttle.
	restarted := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, err := restarted.Run(context.Background(), "provider-1", "scene-1", "operator-1")
	if !hasFailureCode(err, "rate_limited") || !metadata.RetryAt(err).Equal(hold) || len(plugins.calls) != 1 {
		t.Fatalf("the hold was lost on restart: %v retry=%v calls=%d", err, metadata.RetryAt(err), len(plugins.calls))
	}
}

func TestBuiltInProviderHoldSurvivesAServiceRestart(t *testing.T) {
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"3600"}},
			Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})}
	repository := &holdingRepository{providerRepositoryStub: &providerRepositoryStub{provider: storage.MetadataProvider{
		ID: "provider-1", LibraryID: "library-1", Key: "custom", Version: "1", Adapter: storage.MetadataProviderAdapterCustomJSON,
		Enabled: true, OutboundEnabled: true, Endpoint: "https://metadata.invalid/claims", AllowedFields: []string{"name"},
		Timeout: time.Second, MaxResultBytes: 8192, RequestBudget: 1}, entity: storage.CatalogEntityGraph{Entity: storage.CatalogEntity{
		ID: "entity-1", LibraryID: "library-1", Kind: storage.CatalogEntityPerformer, Name: "Performer"}}},
		holds: map[string]time.Time{}}
	first := metadata.New(repository, metadata.Config{HTTPClient: client, Secrets: secretResolverStub{}})
	if _, err := first.Run(context.Background(), "provider-1", "entity-1", "operator-1"); !hasFailureCode(err, "rate_limited") {
		t.Fatalf("first run: %v", err)
	}
	hold := repository.holds["provider-1"]
	if hold.Before(time.Now().Add(3590*time.Second)) || requests != 1 {
		t.Fatalf("the 429 Retry-After was not stored as the hold: %v requests=%d", hold, requests)
	}
	restarted := metadata.New(repository, metadata.Config{HTTPClient: client, Secrets: secretResolverStub{}})
	_, err := restarted.Run(context.Background(), "provider-1", "entity-1", "operator-1")
	if !hasFailureCode(err, "rate_limited") || !metadata.RetryAt(err).Equal(hold) || requests != 1 {
		t.Fatalf("the hold was lost on restart: %v retry=%v requests=%d", err, metadata.RetryAt(err), requests)
	}
}

func TestProviderHoldIsBoundedToAYear(t *testing.T) {
	repository := &holdingRepository{providerRepositoryStub: pluginRepository(), holds: map[string]time.Time{}}
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeFailed,
		Failure: &extensions.MetadataFetchFailure{Code: "rate_limited", RetryAfterSeconds: 10 * 365 * 86400}}
	service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, _ = service.Run(context.Background(), "provider-1", "scene-1", "operator-1")
	if hold := repository.holds["provider-1"]; hold.After(time.Now().Add(366*24*time.Hour)) || hold.Before(time.Now().Add(364*24*time.Hour)) {
		t.Fatalf("a hold is at most 365 days: %v", hold)
	}
}
