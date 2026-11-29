package httpapi_test

import (
	"context"
	"net/http"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// studioRefreshFixture is a studio with one scene and providers of every
// kind a forced studio refresh must choose between.
type studioRefreshFixture struct {
	database  *storage.Database
	library   storage.Library
	studio    storage.CatalogEntity
	scene     storage.Scene
	providers map[string]storage.MetadataProvider
}

func newStudioRefreshFixture(t *testing.T) studioRefreshFixture {
	t.Helper()
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityStudio, Name: "Studio",
	})
	if err != nil {
		t.Fatalf("create studio: %v", err)
	}
	if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityStudio, []string{studio.ID}); err != nil {
		t.Fatalf("link studio scene: %v", err)
	}
	providers := map[string]storage.MetadataProvider{}
	for key, outbound := range map[string]bool{"stashdb": true, "theporndb": true, "fansdb": false} {
		provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
			LibraryID: library.ID, Key: key, Name: key, Version: "1",
			Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
			Endpoint: "https://metadata.example/graphql", AllowedFields: []string{"external_alias"},
		})
		if err != nil {
			t.Fatalf("create %s provider: %v", key, err)
		}
		if provider, err = database.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
			OutboundEnabled: outbound, RefreshIntervalHours: 24, ContentProfile: storage.MetadataContentProfileAdult,
		}, "operator"); err != nil {
			t.Fatalf("set %s policy: %v", key, err)
		}
		providers[key] = provider
	}
	// An outbound provider that is not a stash-box is never part of a studio refresh.
	custom, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "custom", Name: "Custom", Version: "1",
		Adapter: storage.MetadataProviderAdapterCustomJSON, Endpoint: "https://metadata.example/claims",
		AllowedFields: []string{"external_alias"}, OutboundEnabled: true, Timeout: time.Second,
		MaxResultBytes: 65536, RequestBudget: 2,
	})
	if err != nil {
		t.Fatalf("create custom provider: %v", err)
	}
	providers["custom"] = custom
	return studioRefreshFixture{database: database, library: library, studio: studio, scene: scene, providers: providers}
}

func (fixture studioRefreshFixture) handler(t *testing.T, jobs httpapi.JobService, queue metadataservice.ProviderRunQueue) http.Handler {
	t.Helper()
	return httpapi.NewTestHandler(t, httpapi.Dependencies{
		StudioRefreshes: metadataservice.NewStudioRefreshes(fixture.database, queue),
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: fixture.database, Metadata: fixture.database, Jobs: jobs,
		JobRecords: fixture.database, Entities: fixture.database,
	}).Routes()
}

func (fixture studioRefreshFixture) path() string {
	return "/api/v1/libraries/" + fixture.library.ID + "/studios/" + fixture.studio.ID + "/metadata/refreshes"
}

func (fixture studioRefreshFixture) jobKeys(t *testing.T) []string {
	t.Helper()
	jobs, err := fixture.database.ListJobs(context.Background(), storage.ListJobsParams{
		LibraryID: fixture.library.ID, Type: storage.JobTypeMetadataProvider, Limit: 50})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	keys := make([]string, len(jobs))
	for index, job := range jobs {
		keys[index] = job.IdempotencyKey
	}
	sort.Strings(keys)
	return keys
}

// expectedKeys are the hour-bucket idempotency keys a forced studio refresh
// gives each (provider, entity) pair: one job per pair per UTC hour.
func (fixture studioRefreshFixture) expectedKeys(hour string, providerKeys ...string) []string {
	var keys []string
	for _, providerKey := range providerKeys {
		for _, entityID := range []string{fixture.studio.ID, fixture.scene.ID} {
			keys = append(keys, "fs-"+fixture.studio.ID+"-"+fixture.providers[providerKey].ID+"-"+entityID+"-"+hour)
		}
	}
	sort.Strings(keys)
	return keys
}

func newStudioRefreshJobs(t *testing.T, database *storage.Database) *jobservice.Service {
	t.Helper()
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create job service: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func TestForcedStudioRefreshQueuesEnabledOutboundStashBoxProvidersUnderHourKeys(t *testing.T) {
	fixture := newStudioRefreshFixture(t)
	jobs := newStudioRefreshJobs(t, fixture.database)
	routes := fixture.handler(t, jobs, jobs)
	before := time.Now().UTC().Format("2006010215")
	first := performJSONRequest(t, routes, http.MethodPost, fixture.path(), nil, http.StatusAccepted)
	after := time.Now().UTC().Format("2006010215")
	if len(first) != 4 || first["studioId"] != fixture.studio.ID || first["providerCount"] != float64(2) ||
		first["entityCount"] != float64(2) || first["queued"] != float64(4) {
		t.Fatalf("studio refresh response = %#v", first)
	}
	keys := fixture.jobKeys(t)
	if !equalStrings(keys, fixture.expectedKeys(before, "stashdb", "theporndb")) &&
		!equalStrings(keys, fixture.expectedKeys(after, "stashdb", "theporndb")) {
		t.Fatalf("studio refresh job keys = %v, want stashdb and theporndb for the studio and its scene in hour %s", keys, before)
	}
	second := performJSONRequest(t, routes, http.MethodPost, fixture.path(), nil, http.StatusAccepted)
	if second["queued"] != float64(0) || second["providerCount"] != float64(2) || second["entityCount"] != float64(2) {
		t.Fatalf("a repeat within the hour = %#v", second)
	}
	if got := fixture.jobKeys(t); !equalStrings(got, keys) {
		t.Fatalf("a repeat within the hour changed the jobs: %v", got)
	}
}

// failingRunQueue fails one queued run, then behaves.
type failingRunQueue struct {
	metadataservice.ProviderRunQueue
	calls  atomic.Int32
	failAt int32
	err    error
}

func (queue *failingRunQueue) QueueProviderRun(ctx context.Context, libraryID string,
	run metadataservice.QueuedProviderRun) (bool, error) {
	if queue.calls.Add(1) == queue.failAt {
		return false, queue.err
	}
	return queue.ProviderRunQueue.QueueProviderRun(ctx, libraryID, run)
}

func TestForcedStudioRefreshRetryAfterPartialFailureKeepsQueuedChildrenIdempotent(t *testing.T) {
	fixture := newStudioRefreshFixture(t)
	jobs := newStudioRefreshJobs(t, fixture.database)
	routes := fixture.handler(t, jobs, &failingRunQueue{ProviderRunQueue: jobs, failAt: 3, err: storage.ErrInvalidJob})
	failed := performJSONRequest(t, routes, http.MethodPost, fixture.path(), nil, http.StatusBadRequest)
	if apiErrorCode(failed) != "invalid_job_request" {
		t.Fatalf("a failed child start answers as a job error: %#v", failed)
	}
	if queued := fixture.jobKeys(t); len(queued) != 2 {
		t.Fatalf("the fan-out stops at the failed child, keeping the two before it: %v", queued)
	}
	retry := performJSONRequest(t, routes, http.MethodPost, fixture.path(), nil, http.StatusAccepted)
	if retry["queued"] != float64(2) || retry["providerCount"] != float64(2) || retry["entityCount"] != float64(2) {
		t.Fatalf("the retry queues only the children not yet queued: %#v", retry)
	}
	if keys := fixture.jobKeys(t); len(keys) != 4 {
		t.Fatalf("the retry duplicated or lost children: %v", keys)
	}
}

func TestForcedStudioRefreshOfAnUnknownStudioIsNotFound(t *testing.T) {
	fixture := newStudioRefreshFixture(t)
	jobs := newStudioRefreshJobs(t, fixture.database)
	routes := fixture.handler(t, jobs, jobs)
	missing := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+fixture.library.ID+
		"/studios/"+fixture.scene.ID+"/metadata/refreshes", nil, http.StatusNotFound)
	if apiErrorCode(missing) != "metadata_not_found" {
		t.Fatalf("an unknown studio = %#v", missing)
	}
}
