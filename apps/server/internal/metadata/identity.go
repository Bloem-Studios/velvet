package metadata

import (
	"context"
	"encoding/json"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// identityAliasRepository links a performer to a website provider whose
// profile URL another provider listed. *storage.Database implements it.
type identityAliasRepository interface {
	ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error)
	LinkMetadataIdentityAlias(context.Context, string, string, string) (bool, error)
}

// linkIdentityAliases gives each enabled website provider in the library the
// performer's ID on that site when source's urls claims name its profile.
// Linking is best effort: a failure leaves the alias for the next refresh.
func (service *Service) linkIdentityAliases(ctx context.Context, source storage.MetadataProvider, entityID string,
	claims []storage.ProviderMetadataClaim) {
	repository, ok := service.repository.(identityAliasRepository)
	if !ok || service.plugins == nil || source.IsWebsitePlugin() {
		return
	}
	urls := []string{}
	for _, item := range claims {
		if item.Field != "urls" {
			continue
		}
		var values []struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(item.ValueJSON, &values) == nil {
			for _, value := range values {
				urls = append(urls, value.URL)
			}
		}
	}
	if len(urls) == 0 {
		return
	}
	providers, err := repository.ListMetadataProviders(ctx, source.LibraryID)
	if err != nil {
		return
	}
	for _, provider := range providers {
		if provider.ID == source.ID || !provider.Enabled || !provider.IsWebsitePlugin() {
			continue
		}
		plugin, err := service.plugins.MetadataProviderPlugin(ctx, provider.PluginID)
		if err != nil || len(plugin.IdentityURLs) == 0 {
			continue
		}
		for _, raw := range urls {
			if id, ok := identityID(plugin.IdentityURLs, raw); ok {
				_, _ = repository.LinkMetadataIdentityAlias(ctx, provider.ID, entityID, id)
				break
			}
		}
	}
}

func identityID(patterns []string, raw string) (string, bool) {
	for _, pattern := range patterns {
		if id, ok := storage.IdentityURLExternalID(pattern, raw); ok {
			return id, true
		}
	}
	return "", false
}
