package metadata_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestExplicitPerformerGalleryPullLeavesMetadataAndAutomaticPolicyUnchanged(t *testing.T) {
	plugins := recordedStashBox(t, "performer-merged-identity-with-images")
	repository := stashBoxPluginRepository(catalogEntity("performer-1", storage.CatalogEntityPerformer, "Local name",
		storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: "new-id"}),
		"external_alias", "name", "aliases", "images", "performer_image_set")
	repository.provider.ImageHosts = []string{"images.stashdb.org"}
	approvedHosts(&repository.provider, "stashdb.org", "images.stashdb.org")
	service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK), Secrets: secretResolverStub{},
		Plugins: plugins, ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	result, err := service.RunWithOptions(context.Background(), "provider-1", "performer-1", "operator",
		metadata.RunOptions{PullGalleries: true})
	if err != nil || result.ImportedImageCount == 0 || result.GalleryImportFailed || repository.galleryImport == nil {
		t.Fatalf("explicit pull with automatic imports disabled: %#v, %v", result, err)
	}
	if len(repository.claims) != 0 || repository.provider.AutoGalleryPull {
		t.Fatalf("gallery pull changed metadata or automatic policy: %#v", repository.claims)
	}
	calls := len(plugins.calls)
	repository.entity.Aliases = nil
	if _, err := service.RunWithOptions(context.Background(), "provider-1", "performer-1", "operator", metadata.RunOptions{PullGalleries: true}); err == nil || len(plugins.calls) != calls {
		t.Fatal("an unmatched performer started an outbound gallery pull")
	}
}

type manualWebsiteRepository struct {
	*providerRepositoryStub
	galleries []string
}

func (repository *manualWebsiteRepository) ProviderGalleryExists(context.Context, string, string) (bool, error) {
	return true, nil
}
func (repository *manualWebsiteRepository) ImportProviderGallery(ctx context.Context, value storage.ProviderGalleryImport) (storage.CatalogGallery, error) {
	if !value.ManualPull {
		return storage.CatalogGallery{}, storage.ErrMetadataProviderInvalid
	}
	repository.galleries = append(repository.galleries, value.GalleryExternalID)
	return repository.providerRepositoryStub.ImportProviderGallery(ctx, value)
}

func TestExplicitWebsitePullRevisitsExistingSetsAcrossBatchesAndReportsMissingPhotos(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
			provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "babepedia", Name: "Babepedia",
				Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBabepediaPluginID,
				Enabled: true, OutboundEnabled: true, Endpoint: "https://www.babepedia.com", ImageHosts: []string{"www.babepedia.com"},
				AllowedFields: []string{"aliases", "performer_image_set", "image_set_refs"}, Timeout: time.Second, MaxResultBytes: 1 << 20, RequestBudget: 4}
			approvedHosts(&provider, "www.babepedia.com")
			repository := &manualWebsiteRepository{providerRepositoryStub: &providerRepositoryStub{provider: provider,
				entity: catalogEntity("performer-1", storage.CatalogEntityPerformer, "Riley", storage.CatalogEntityAlias{Namespace: "babepedia", ExternalID: "Riley_Reid"})}}
			refs := []map[string]string{}
			responses := map[string]extensions.MetadataProviderResult{}
			for n := 1; n <= 10; n++ {
				external := fmt.Sprintf("Riley_Reid/%d", n)
				refs = append(refs, map[string]string{"externalId": external, "galleryExternalId": fmt.Sprintf("babepedia-gallery:%d", n)})
				responses[external] = galleryFetch(n)
			}
			if partial {
				responses["Riley_Reid/9"] = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeNoMatch}
			}
			encodedRefs, _ := json.Marshal(refs)
			plugins := &pluginProvidersStub{status: extensions.MetadataProviderPlugin{ID: storage.MetadataBabepediaPluginID, State: extensions.MetadataPluginReady}, byExternalID: responses,
				result: extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeMatched, Claims: []extensions.MetadataFetchClaim{
					{Field: "aliases", Value: json.RawMessage(`["Do not change this"]`)},
					{Field: "performer_image_set", Value: gallerySetJSON("Riley_Reid:images")},
					{Field: "image_set_refs", Value: encodedRefs}}}}
			service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK), Plugins: plugins,
				ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
			result, err := service.RunWithOptions(context.Background(), "provider-1", "performer-1", "operator", metadata.RunOptions{PullGalleries: true})
			want := 11
			if partial {
				want--
			}
			if err != nil || result.GalleryImportFailed != partial || result.ImportedImageCount != want || len(repository.galleries) != want || len(plugins.calls) != 11 || len(repository.claims) != 0 {
				t.Fatalf("website pull lost a batch, duplicated a set, changed metadata, or hid a failure: %#v, galleries=%v calls=%d, %v", result, repository.galleries, len(plugins.calls), err)
			}
		})
	}
}
