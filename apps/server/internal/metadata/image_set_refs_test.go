package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// refsRepository answers only which provider galleries Core already has.
type refsRepository struct {
	Repository
	imported map[string]bool
}

func (repository refsRepository) ProviderGalleryExists(_ context.Context, _, galleryExternalID string) (bool, error) {
	return repository.imported[galleryExternalID], nil
}

// refsPlugins answers each gallery fetch by its external ID and records
// which were asked for.
type refsPlugins struct {
	byExternalID map[string]extensions.MetadataProviderResult
	asked        map[string]bool
	order        []string
}

func (*refsPlugins) MetadataProviderPlugin(context.Context, string) (extensions.MetadataProviderPlugin, error) {
	return extensions.MetadataProviderPlugin{ID: storage.MetadataBabepediaPluginID, State: extensions.MetadataPluginReady}, nil
}

func (plugins *refsPlugins) InvokeMetadataProvider(_ context.Context, _ string,
	call extensions.MetadataProviderCall) (extensions.MetadataProviderResult, error) {
	plugins.asked[call.Request.Entity.ExternalID] = true
	plugins.order = append(plugins.order, call.Request.Entity.ExternalID)
	result, ok := plugins.byExternalID[call.Request.Entity.ExternalID]
	if !ok {
		return extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeNoMatch}, nil
	}
	return result, nil
}

func (*refsPlugins) InvokeMetadataCandidateImages(context.Context, string,
	extensions.MetadataCandidateImagesCall) (extensions.MetadataCandidateImagesResult, error) {
	return extensions.MetadataCandidateImagesResult{}, nil
}

func galleryResult(n int) extensions.MetadataProviderResult {
	value := fmt.Sprintf(`{"performerExternalId":"Riley_Reid","galleryExternalId":"babepedia-gallery:%d","title":"g",
		"images":[{"externalId":"babepedia:g%d","url":"https://www.babepedia.com/pics/%d.jpg"}]}`, n, n, n)
	return extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeMatched, Requests: 1,
		Claims: []extensions.MetadataFetchClaim{{Field: "performer_image_set", Value: json.RawMessage(value),
			Evidence: json.RawMessage(`{}`), Confidence: 1, Authority: 50}}}
}

func rateLimitedResult() extensions.MetadataProviderResult {
	return extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeFailed,
		Failure: &extensions.MetadataFetchFailure{Code: "rate_limited", RetryAfterSeconds: 120}}
}

func refsClaims(ns ...int) []storage.ProviderMetadataClaim {
	refs := []map[string]string{}
	for _, n := range ns {
		refs = append(refs, map[string]string{"externalId": fmt.Sprintf("Riley_Reid/%d", n),
			"galleryExternalId": fmt.Sprintf("babepedia-gallery:%d", n), "title": "g"})
	}
	encoded, _ := json.Marshal(refs)
	return []storage.ProviderMetadataClaim{{Field: "image_set_refs", ValueJSON: encoded}}
}

func refsFixture(results map[string]extensions.MetadataProviderResult) (*Service, *refsPlugins, storage.MetadataProvider,
	providerRequest) {
	plugins := &refsPlugins{byExternalID: results, asked: map[string]bool{}}
	service := &Service{repository: refsRepository{imported: map[string]bool{"babepedia-gallery:1": true}},
		plugins: plugins, holds: &memoryHolds{holds: map[string]time.Time{}}}
	websiteProvider := storage.MetadataProvider{ID: "site", Key: "babepedia", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataBabepediaPluginID, RequestBudget: 4, MaxResultBytes: 1 << 20,
		AllowedFields: []string{"performer_image_set"}}
	requestBody := providerRequest{Entity: providerEntity{Kind: "performer", ProviderID: "Riley_Reid"}}
	return service, plugins, websiteProvider, requestBody
}

func TestRefsFetchUpToEightNewGalleriesAndReportTheRest(t *testing.T) {
	results := map[string]extensions.MetadataProviderResult{"Riley_Reid/12": rateLimitedResult()}
	for n := 2; n <= 11; n++ {
		results[fmt.Sprintf("Riley_Reid/%d", n)] = galleryResult(n)
	}
	service, plugins, websiteProvider, requestBody := refsFixture(results)
	claims := refsClaims(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
	extra, walk := service.followImageSetRefs(context.Background(), websiteProvider, requestBody, claims, "public")
	if len(extra) != 8 || walk.remaining != true || !walk.retryAt.IsZero() {
		t.Fatalf("extra %d walk %+v", len(extra), walk)
	}
	for _, item := range extra {
		if item.Field != "performer_image_set" {
			t.Fatalf("field %s", item.Field)
		}
	}
	if plugins.asked["Riley_Reid/1"] {
		t.Fatal("an imported gallery was fetched again")
	}
	if strings.Join(plugins.order, ",") != "Riley_Reid/2,Riley_Reid/3,Riley_Reid/4,Riley_Reid/5,Riley_Reid/6,Riley_Reid/7,Riley_Reid/8,Riley_Reid/9" {
		t.Fatalf("fetched %v", plugins.order)
	}
}

func TestRefsStopAtARateLimit(t *testing.T) {
	service, plugins, websiteProvider, requestBody := refsFixture(map[string]extensions.MetadataProviderResult{
		"Riley_Reid/12": rateLimitedResult(), "Riley_Reid/2": galleryResult(2)})
	claims := refsClaims(12, 2)
	before := time.Now()
	extra, walk := service.followImageSetRefs(context.Background(), websiteProvider, requestBody, claims, "public")
	if len(extra) != 0 || !walk.remaining || walk.retryAt.IsZero() {
		t.Fatalf("extra %d walk %+v", len(extra), walk)
	}
	if walk.retryAt.Before(before.Add(119 * time.Second)) {
		t.Fatalf("retry at %v does not honor Retry-After", walk.retryAt)
	}
	if plugins.asked["Riley_Reid/2"] {
		t.Fatal("a gallery was fetched after the provider rate-limited the walk")
	}
	if held := service.providerHold(context.Background(), websiteProvider); !held.Equal(walk.retryAt) {
		t.Fatalf("provider held until %v, walk retries at %v", held, walk.retryAt)
	}
}

func TestRefsStopWhileTheProviderIsHeld(t *testing.T) {
	service, plugins, websiteProvider, requestBody := refsFixture(map[string]extensions.MetadataProviderResult{
		"Riley_Reid/2": galleryResult(2)})
	until := time.Now().Add(time.Hour)
	service.holdProvider(context.Background(), websiteProvider, until, holdReason(true))
	extra, walk := service.followImageSetRefs(context.Background(), websiteProvider, requestBody, refsClaims(2), "public")
	if len(extra) != 0 || !walk.remaining || !walk.retryAt.Equal(until) || len(plugins.order) != 0 {
		t.Fatalf("extra %d walk %+v asked %v", len(extra), walk, plugins.order)
	}
}

func TestRefsThatAllFailEndTheWalk(t *testing.T) {
	// Ten new refs, none of which yields a usable gallery: the walk ends
	// even though refs were left unfetched, so a gallery that always fails
	// cannot requeue the performer forever.
	results := map[string]extensions.MetadataProviderResult{
		"Riley_Reid/2": {Outcome: extensions.MetadataOutcomeFailed, Failure: &extensions.MetadataFetchFailure{Code: "not_found"}},
		"Riley_Reid/3": galleryResult(99), // a gallery other than the one the ref named
	}
	service, plugins, websiteProvider, requestBody := refsFixture(results)
	extra, walk := service.followImageSetRefs(context.Background(), websiteProvider, requestBody,
		refsClaims(2, 3, 4, 5, 6, 7, 8, 9, 10, 11), "public")
	if len(extra) != 0 || walk.remaining || !walk.retryAt.IsZero() {
		t.Fatalf("extra %d walk %+v", len(extra), walk)
	}
	if len(plugins.order) != maximumImageSetRefsPerRun {
		t.Fatalf("asked %v", plugins.order)
	}
}

func TestRefsAllFetchedEndTheWalk(t *testing.T) {
	service, _, websiteProvider, requestBody := refsFixture(map[string]extensions.MetadataProviderResult{
		"Riley_Reid/2": galleryResult(2), "Riley_Reid/3": galleryResult(3)})
	extra, walk := service.followImageSetRefs(context.Background(), websiteProvider, requestBody, refsClaims(1, 2, 3), "public")
	if len(extra) != 2 || walk.remaining || !walk.retryAt.IsZero() || walk.requests != 2 {
		t.Fatalf("extra %d walk %+v", len(extra), walk)
	}
}

func TestWithoutFieldDropsImageSetRefs(t *testing.T) {
	claims := append(refsClaims(2), storage.ProviderMetadataClaim{Field: "aliases"})
	kept := withoutField(claims, "image_set_refs")
	if len(kept) != 1 || kept[0].Field != "aliases" || len(claims) != 2 {
		t.Fatalf("kept %+v from %+v", kept, claims)
	}
}

func TestRefsStopWhenTheRunIsAlmostOutOfTime(t *testing.T) {
	service, plugins, websiteProvider, requestBody := refsFixture(map[string]extensions.MetadataProviderResult{
		"Riley_Reid/2": galleryResult(2)})
	ctx, cancel := context.WithTimeout(context.Background(), imageSetRefReserve/2)
	defer cancel()
	extra, walk := service.followImageSetRefs(ctx, websiteProvider, requestBody, refsClaims(2), "public")
	if len(extra) != 0 || walk.remaining || !walk.retryAt.IsZero() || len(plugins.order) != 0 {
		t.Fatalf("extra %d walk %+v asked %v", len(extra), walk, plugins.order)
	}
}
