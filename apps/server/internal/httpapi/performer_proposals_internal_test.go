package httpapi

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The review queue links each provider ID to its own provider's page where the provider serves
// record pages, and to no page where it does not.
func TestPerformerProposalPagesLinkEachProvidersOwnRecordPage(t *testing.T) {
	pages := newPerformerProposalPages([]storage.MetadataProvider{
		{Key: "stashdb", Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
			Endpoint: "https://stash.example/graphql"},
		{Key: "theporndb", Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
			Endpoint: "https://tpdb.example/graphql?token=never-linked"},
		{Key: "javdb", Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataJavDBPluginID,
			Endpoint: "https://javdb.example/"},
	})
	for _, test := range []struct{ namespace, id, want string }{
		{"stashdb", "a02ac289", "https://stash.example/performers/a02ac289"},
		{"theporndb", "80abd86c", "https://tpdb.example/performers/80abd86c"},
		{"javdb", "x1", ""},
		{"unknown", "x2", ""},
	} {
		if got := pages.url(test.namespace, test.id); got != test.want {
			t.Errorf("%s %s = %q, want %q", test.namespace, test.id, got, test.want)
		}
	}
}
