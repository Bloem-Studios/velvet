package metadata_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// pullingRepository keeps queued image pulls in memory beside the provider
// stub, as storage does in provider_image_pulls.
type pullingRepository struct {
	*providerRepositoryStub
	mu        sync.Mutex
	pulls     map[string]storage.ProviderImagePull
	claimed   map[string]bool
	completed int
	retried   []storage.ProviderImagePull
	revision  int64
}

func (repository *pullingRepository) EnqueueProviderImagePull(_ context.Context, pull storage.ProviderImagePull) error {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.revision++
	pull.Revision, pull.DueAt = repository.revision, time.Now()
	repository.pulls[pull.ProviderID+"/"+pull.EntityID] = pull
	return nil
}

func (repository *pullingRepository) ClaimDueProviderImagePulls(_ context.Context, now time.Time, limit int,
	_ time.Duration) ([]storage.ProviderImagePull, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	var due []storage.ProviderImagePull
	for key, pull := range repository.pulls {
		if len(due) < limit && !repository.claimed[key] && !pull.DueAt.After(now) {
			repository.claimed[key] = true
			due = append(due, pull)
		}
	}
	return due, nil
}

func (repository *pullingRepository) CompleteProviderImagePull(_ context.Context, providerID, entityID string, revision int64) error {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	key := providerID + "/" + entityID
	if repository.pulls[key].Revision == revision {
		delete(repository.pulls, key)
		delete(repository.claimed, key)
	}
	repository.completed++
	return nil
}

func (repository *pullingRepository) RetryProviderImagePull(_ context.Context, providerID, entityID string, revision int64,
	dueAt time.Time, code string) error {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	key := providerID + "/" + entityID
	pull := repository.pulls[key]
	if pull.Revision == revision {
		pull.Attempts, pull.DueAt, pull.LastError = pull.Attempts+1, dueAt, code
		repository.pulls[key] = pull
		delete(repository.claimed, key)
		repository.retried = append(repository.retried, pull)
	}
	return nil
}

func (repository *pullingRepository) waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		repository.mu.Lock()
		finished := done()
		repository.mu.Unlock()
		if finished {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the image pull did not finish")
}

func imagePullService(t *testing.T, client *http.Client) (*metadata.Service, *pullingRepository) {
	t.Helper()
	plugins := recordedStashBox(t, "scene-linked-find")
	stub := stashBoxPluginRepository(catalogEntity("scene-1", "scene", "Local scene",
		storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: "remote-scene"}),
		"external_alias", "title", "images", "scene_image_set")
	stub.provider.AutoGalleryPull, stub.provider.ImageHosts = true, []string{"images.stashdb.org"}
	approvedHosts(&stub.provider, "stashdb.org", "images.stashdb.org")
	repository := &pullingRepository{providerRepositoryStub: stub, pulls: map[string]storage.ProviderImagePull{},
		claimed: map[string]bool{}}
	service := metadata.New(repository, metadata.Config{HTTPClient: client, Secrets: secretResolverStub{}, Plugins: plugins,
		ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	service.StartImagePulls(1)
	t.Cleanup(func() { _ = service.StopImagePulls() })
	return service, repository
}

func imageResponses(status int) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if status != http.StatusOK {
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		header := make(http.Header)
		header.Set("Content-Type", "image/jpeg")
		return &http.Response{StatusCode: http.StatusOK, Header: header,
			Body: io.NopCloser(bytes.NewReader([]byte("bounded scene cover " + request.URL.Path)))}, nil
	})}
}

func TestBackgroundRefreshQueuesImagesForThePullWorkers(t *testing.T) {
	service, repository := imagePullService(t, imageResponses(http.StatusOK))
	result, err := service.Run(context.Background(), "provider-1", "scene-1", "system:metadata-refresh")
	if err != nil || !result.ImagePullQueued || result.ImportedImageCount != 0 {
		t.Fatalf("a background refresh must queue its images instead of downloading them: %#v, %v", result, err)
	}
	repository.waitFor(t, func() bool { return repository.completed == 1 })
	if repository.galleryImport == nil || len(repository.galleryImport.Files) == 0 || len(repository.artworkRequestKeys) == 0 {
		t.Fatalf("the pull worker did not import the queued images: %#v", repository.galleryImport)
	}
}

func TestInteractiveRefreshStillDownloadsImagesWhileThePersonWaits(t *testing.T) {
	service, repository := imagePullService(t, imageResponses(http.StatusOK))
	result, err := service.Run(context.Background(), "provider-1", "scene-1", "operator-1")
	if err != nil || result.ImagePullQueued || result.ImportedImageCount == 0 {
		t.Fatalf("an interactive refresh must download its images itself: %#v, %v", result, err)
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.pulls) != 0 {
		t.Fatalf("an interactive refresh queued a pull: %#v", repository.pulls)
	}
}

func TestImagePullThatDownloadsNothingIsRetriedLater(t *testing.T) {
	service, repository := imagePullService(t, imageResponses(http.StatusServiceUnavailable))
	started := time.Now()
	if _, err := service.Run(context.Background(), "provider-1", "scene-1", "system:metadata-refresh"); err != nil {
		t.Fatal(err)
	}
	repository.waitFor(t, func() bool { return len(repository.retried) == 1 })
	retry := repository.retried[0]
	if retry.Attempts != 1 || retry.LastError != "image_download_failed" || !retry.DueAt.After(started.Add(time.Minute)) {
		t.Fatalf("a failed pull must wait before its next attempt: %#v", retry)
	}
	if repository.completed != 0 {
		t.Fatal("a pull that may still succeed was dropped")
	}
}

// websitePullRepository records every gallery a pull imports and every
// interest refresh it asks for.
type websitePullRepository struct {
	*pullingRepository
	galleries []string
	requeued  []string
}

func (repository *websitePullRepository) ImportProviderGallery(ctx context.Context,
	value storage.ProviderGalleryImport) (storage.CatalogGallery, error) {
	repository.mu.Lock()
	repository.galleries = append(repository.galleries, value.GalleryExternalID)
	repository.mu.Unlock()
	return repository.pullingRepository.ImportProviderGallery(ctx, value)
}

func (repository *websitePullRepository) RequeueMetadataInterest(_ context.Context, providerID, entityID string,
	_ time.Time) error {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	repository.requeued = append(repository.requeued, providerID+"/"+entityID)
	return nil
}

func TestWebsiteImagePullImportsEverySetAndResumesTheWalk(t *testing.T) {
	provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "babepedia", Name: "Babepedia",
		Version: "1", Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBabepediaPluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Enabled: true, OutboundEnabled: true, AutoGalleryPull: true,
		Endpoint: "https://www.babepedia.com", ImageHosts: []string{"www.babepedia.com"},
		AllowedFields: []string{"external_alias", "performer_image_set"},
		Timeout:       time.Second, MaxResultBytes: 64 << 10, RequestBudget: 4}
	approvedHosts(&provider, "www.babepedia.com")
	stub := &providerRepositoryStub{provider: provider, entity: catalogEntity("performer-1", storage.CatalogEntityPerformer, "Rilla Rook")}
	repository := &websitePullRepository{pullingRepository: &pullingRepository{providerRepositoryStub: stub,
		pulls: map[string]storage.ProviderImagePull{}, claimed: map[string]bool{}}}
	service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK), Secrets: secretResolverStub{},
		ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	service.StartImagePulls(1)
	t.Cleanup(func() { _ = service.StopImagePulls() })
	wrapped := []byte(`{"sets":[
		{"performerExternalId":"Riley_Reid","galleryExternalId":"Riley_Reid:images","title":"Rilla Rook",
			"images":[{"externalId":"babepedia:1","url":"https://www.babepedia.com/pics/a.jpg"}]},
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:1","title":"Gallery",
			"images":[{"externalId":"babepedia:2","url":"https://www.babepedia.com/pics/b.jpg"}]}],"continue":true}`)
	if err := repository.EnqueueProviderImagePull(context.Background(), storage.ProviderImagePull{ProviderID: provider.ID,
		EntityID: "performer-1", EntityKind: "performer", Actor: "system:metadata-refresh", ImageSetJSON: wrapped}); err != nil {
		t.Fatal(err)
	}
	repository.waitFor(t, func() bool { return repository.completed == 1 })
	// The pull completes before it requeues the walk. Stopping waits for the
	// running pull, so its requeue is done.
	_ = service.StopImagePulls()
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if strings.Join(repository.galleries, ",") != "Riley_Reid:images,babepedia-gallery:1" {
		t.Fatalf("the pull did not import every set: %v", repository.galleries)
	}
	if strings.Join(repository.requeued, ",") != "provider-1/performer-1" {
		t.Fatalf("a pull that continues the walk must requeue the performer: %v", repository.requeued)
	}
}

// galleryLookupPullRepository also answers which galleries the provider
// already imported, as storage does.
type galleryLookupPullRepository struct {
	*websitePullRepository
	imported  map[string]bool
	lookupErr error
}

func (repository *galleryLookupPullRepository) ProviderGalleryExists(_ context.Context, _, galleryExternalID string) (bool, error) {
	repository.mu.Lock()
	defer repository.mu.Unlock()
	return repository.imported[galleryExternalID], repository.lookupErr
}

// runWebsitePull queues one website pull of wrapped and waits until its
// worker has finished, requeue included.
func runWebsitePull(t *testing.T, wrapped string, imported map[string]bool) *galleryLookupPullRepository {
	t.Helper()
	return runWebsitePullWithLookupError(t, wrapped, imported, nil)
}

func runWebsitePullWithLookupError(t *testing.T, wrapped string, imported map[string]bool,
	lookupErr error) *galleryLookupPullRepository {
	t.Helper()
	provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "babepedia", Name: "Babepedia",
		Version: "1", Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBabepediaPluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Enabled: true, OutboundEnabled: true, AutoGalleryPull: true,
		Endpoint: "https://www.babepedia.com", ImageHosts: []string{"www.babepedia.com"},
		AllowedFields: []string{"external_alias", "performer_image_set"},
		Timeout:       time.Second, MaxResultBytes: 64 << 10, RequestBudget: 4}
	approvedHosts(&provider, "www.babepedia.com")
	stub := &providerRepositoryStub{provider: provider, entity: catalogEntity("performer-1", storage.CatalogEntityPerformer, "Rilla Rook")}
	repository := &galleryLookupPullRepository{websitePullRepository: &websitePullRepository{pullingRepository: &pullingRepository{
		providerRepositoryStub: stub, pulls: map[string]storage.ProviderImagePull{}, claimed: map[string]bool{}}},
		imported: imported, lookupErr: lookupErr}
	service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK), Secrets: secretResolverStub{},
		ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	service.StartImagePulls(1)
	if err := repository.EnqueueProviderImagePull(context.Background(), storage.ProviderImagePull{ProviderID: provider.ID,
		EntityID: "performer-1", EntityKind: "performer", Actor: "system:metadata-refresh", ImageSetJSON: []byte(wrapped)}); err != nil {
		t.Fatal(err)
	}
	repository.waitFor(t, func() bool { return repository.completed == 1 })
	// Stopping waits for the running pull, so its requeue (if any) is done.
	_ = service.StopImagePulls()
	return repository
}

func TestWebsitePullWhoseSetsAllFailEndsTheWalk(t *testing.T) {
	// http:// images are refused without a retry, so neither set imports.
	repository := runWebsitePull(t, `{"sets":[
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:1","title":"Gallery",
			"images":[{"externalId":"babepedia:1","url":"http://www.babepedia.com/pics/a.jpg"}]},
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:2","title":"Gallery",
			"images":[{"externalId":"babepedia:2","url":"http://www.babepedia.com/pics/b.jpg"}]}],"continue":true}`, nil)
	if len(repository.retried) != 0 || len(repository.requeued) != 0 {
		t.Fatalf("a pull that imported nothing must not resume the walk: retried %v requeued %v",
			repository.retried, repository.requeued)
	}
}

func TestWebsitePullThatOnlyReimportsAKnownGalleryEndsTheWalk(t *testing.T) {
	// The profile set imports again, as it does every run, but the one new
	// gallery fails for good: nothing new came in, so the walk ends.
	repository := runWebsitePull(t, `{"sets":[
		{"performerExternalId":"Riley_Reid","galleryExternalId":"Riley_Reid:images","title":"Rilla Rook",
			"images":[{"externalId":"babepedia:1","url":"https://www.babepedia.com/pics/a.jpg"}]},
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:2","title":"Gallery",
			"images":[{"externalId":"babepedia:2","url":"http://www.babepedia.com/pics/b.jpg"}]}],"continue":true}`,
		map[string]bool{"Riley_Reid:images": true})
	if strings.Join(repository.galleries, ",") != "Riley_Reid:images" {
		t.Fatalf("imported %v", repository.galleries)
	}
	if len(repository.requeued) != 0 {
		t.Fatalf("a pull that brought in no new gallery must not resume the walk: %v", repository.requeued)
	}
}

func TestWebsitePullThatImportsANewGalleryResumesTheWalk(t *testing.T) {
	repository := runWebsitePull(t, `{"sets":[
		{"performerExternalId":"Riley_Reid","galleryExternalId":"Riley_Reid:images","title":"Rilla Rook",
			"images":[{"externalId":"babepedia:1","url":"https://www.babepedia.com/pics/a.jpg"}]},
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:2","title":"Gallery",
			"images":[{"externalId":"babepedia:2","url":"https://www.babepedia.com/pics/b.jpg"}]}],"continue":true}`,
		map[string]bool{"Riley_Reid:images": true})
	if strings.Join(repository.requeued, ",") != "provider-1/performer-1" {
		t.Fatalf("a pull that imported a new gallery must resume the walk: %v", repository.requeued)
	}
}

func TestWebsitePullWhoseGalleryLookupFailsDoesNotResumeTheWalk(t *testing.T) {
	repository := runWebsitePullWithLookupError(t, `{"sets":[
		{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:2","title":"Gallery",
			"images":[{"externalId":"babepedia:2","url":"https://www.babepedia.com/pics/b.jpg"}]}],"continue":true}`,
		nil, errors.New("database unavailable"))
	if strings.Join(repository.galleries, ",") != "babepedia-gallery:2" {
		t.Fatalf("imported %v", repository.galleries)
	}
	if len(repository.requeued) != 0 {
		t.Fatalf("a gallery whose lookup failed counted as new: %v", repository.requeued)
	}
}

// A scene's image pull that completes,
// or is removed after its retries, may release the scene's frame-cover gate:
// the metadata service tells its scene-pull callback, which wakes the walk.
func TestACompletedSceneImagePullIsReported(t *testing.T) {
	service, repository := imagePullService(t, imageResponses(http.StatusOK))
	done := make(chan string, 4)
	service.SetScenePullDone(func(sceneID string) { done <- sceneID })
	if _, err := service.Run(context.Background(), "provider-1", "scene-1", "system:metadata-refresh"); err != nil {
		t.Fatal(err)
	}
	repository.waitFor(t, func() bool { return repository.completed == 1 })
	select {
	case sceneID := <-done:
		if sceneID != "scene-1" {
			t.Fatalf("reported scene %q; want scene-1", sceneID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a completed scene image pull was not reported")
	}
}
