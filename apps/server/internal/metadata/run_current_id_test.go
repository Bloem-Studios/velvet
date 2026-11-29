package metadata_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// supersedingRepository reports the IDs a provider said were merged into another the entity holds.
type supersedingRepository struct {
	*providerRepositoryStub
	superseded map[string]bool
}

func (repository supersedingRepository) SupersededProviderIDs(context.Context, string, string) (map[string]bool, error) {
	return repository.superseded, nil
}

// A refresh asks the provider for the surviving ID, not an ID the provider merged into it, even
// when the merged ID sorts first.
func TestRunAsksForTheSurvivingIDNotTheMergedOne(t *testing.T) {
	plugins := recordedStashBox(t, "performer-merged-identity-with-images")
	stub := stashBoxPluginRepository(catalogEntity("performer-1", storage.CatalogEntityPerformer, "Local name",
		storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: "1-merged-id"},
		storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: "9-surviving-id"}),
		"external_alias", "name", "aliases", "images", "performer_image_set")
	stub.provider.ImageHosts = []string{"images.stashdb.org"}
	approvedHosts(&stub.provider, "stashdb.org", "images.stashdb.org")
	repository := supersedingRepository{providerRepositoryStub: stub, superseded: map[string]bool{"1-merged-id": true}}
	service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK), Secrets: secretResolverStub{},
		Plugins: plugins, ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	_, _ = service.RunWithOptions(context.Background(), "provider-1", "performer-1", "operator", metadata.RunOptions{})
	if len(plugins.calls) == 0 || plugins.calls[0].Request.Entity.ExternalID != "9-surviving-id" {
		t.Fatalf("the refresh asked for %#v, want the surviving ID", plugins.calls)
	}
}
