package metadata

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// pluginProvidersStub and providerRepositoryStub live in package metadata_test,
// so this internal test keeps the smallest doubles linkIdentityAliases needs.
// identityPluginStub copies identityURLs for the plugin id, the same way the
// external stub does.
type identityPluginStub struct {
	identityURLs map[string][]string
}

func (stub *identityPluginStub) MetadataProviderPlugin(_ context.Context, id string) (extensions.MetadataProviderPlugin, error) {
	return extensions.MetadataProviderPlugin{IdentityURLs: append([]string(nil), stub.identityURLs[id]...)}, nil
}

func (stub *identityPluginStub) InvokeMetadataProvider(context.Context, string, extensions.MetadataProviderCall) (extensions.MetadataProviderResult, error) {
	return extensions.MetadataProviderResult{}, nil
}

func (stub *identityPluginStub) InvokeMetadataCandidateImages(context.Context, string, extensions.MetadataCandidateImagesCall) (extensions.MetadataCandidateImagesResult, error) {
	return extensions.MetadataCandidateImagesResult{}, nil
}

type identityRepositoryStub struct {
	Repository
	providers []storage.MetadataProvider
	linked    map[string]string
}

func (stub *identityRepositoryStub) ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error) {
	return stub.providers, nil
}

func (stub *identityRepositoryStub) LinkMetadataIdentityAlias(_ context.Context, providerID, entityID, externalID string) (bool, error) {
	stub.linked[providerID+"/"+entityID] = externalID
	return true, nil
}

func TestPrimaryRefreshLinksWebsiteProvidersFromURLs(t *testing.T) {
	repository := &identityRepositoryStub{linked: map[string]string{}, providers: []storage.MetadataProvider{
		{ID: "stashdb", Key: "stashdb", Enabled: true},
		{ID: "babe", Key: "babepedia", Enabled: true, Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBabepediaPluginID},
		{ID: "off", Key: "boobpedia", Enabled: false, Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBoobpediaPluginID},
	}}
	plugins := &identityPluginStub{}
	plugins.identityURLs = map[string][]string{storage.MetadataBabepediaPluginID: {"https://www.babepedia.com/babe/{id}"},
		storage.MetadataBoobpediaPluginID: {"https://www.boobpedia.com/boobs/{id}"}}
	service := New(repository, Config{Plugins: plugins})
	claims := []storage.ProviderMetadataClaim{{Field: "urls", ValueJSON: []byte(
		`[{"url":"https://www.babepedia.com/babe/Riley_Reid"},{"url":"https://www.boobpedia.com/boobs/Riley_Reid"}]`)}}
	service.linkIdentityAliases(context.Background(), repository.providers[0], "performer-1", claims)
	if repository.linked["babe/performer-1"] != "Riley_Reid" || len(repository.linked) != 1 {
		t.Fatalf("linked %v", repository.linked)
	}
}
