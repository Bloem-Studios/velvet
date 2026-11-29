package metadata_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// These tests pin that a stash-box studio search whose
// match is exact (see match_review_exact.go) also approves that studio's
// gallery, as a linked studio does outside a search. A non-exact search
// still awaits Match Review, and the non-search paths do not change.

// studioGalleryRun runs a gallery-importing stash-box connection against the
// recorded studio search, which carries a studio_image_set claim.
func studioGalleryRun(t *testing.T, search studioSearch, options metadata.RunOptions) (*reviewGateRepository, error) {
	t.Helper()
	var aliases []storage.CatalogEntityAlias
	if search.linkedID != "" {
		aliases = append(aliases, storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: search.linkedID})
	}
	plugins := recordedStashBox(t, "studio-manual-search-then-detail")
	for index := range plugins.result.Claims {
		claim := &plugins.result.Claims[index]
		if claim.Field == "name" && search.foundName != "" {
			claim.Value = []byte(`"` + search.foundName + `"`)
		}
	}
	stub := stashBoxPluginRepository(catalogEntity("studio-1", storage.CatalogEntityStudio, search.ownName, aliases...),
		"external_alias", "name", "aliases", "urls", "images", "studio_image_set")
	stub.provider.AutoGalleryPull, stub.provider.ImageHosts = true, []string{"images.example"}
	approvedHosts(&stub.provider, "stashdb.org", "images.example")
	repository := reviewGate(stub)
	if search.decision != "" {
		repository.decisions["remote-studio"] = search.decision
	}
	service := metadata.New(repository, metadata.Config{HTTPClient: imageResponses(http.StatusOK),
		Secrets: secretResolverStub{value: "stash-box-secret"}, Plugins: plugins,
		ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
	_, err := service.RunWithOptions(context.Background(), "provider-1", "studio-1", "operator-1", options)
	return repository, err
}

func requireStudioGalleryImported(t *testing.T, repository *reviewGateRepository, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if repository.galleryImport == nil || len(repository.galleryImport.Files) != 1 || len(repository.claims) == 0 {
		t.Fatalf("studio gallery was not imported: import=%#v claims=%d", repository.galleryImport, len(repository.claims))
	}
}

func requireStudioGalleryAwaitsReview(t *testing.T, repository *reviewGateRepository, err error) {
	t.Helper()
	requireRunFailure(t, err, "match_review_required", "")
	if repository.galleryImport != nil || len(repository.claims) != 0 {
		t.Fatalf("an unapproved studio gallery imported %#v and applied %d claims", repository.galleryImport,
			len(repository.claims))
	}
	if got := strings.Join(repository.recordedIDs(), ","); got != "studio:remote-studio" {
		t.Fatalf("recorded candidates = %q", got)
	}
}

func TestStudioSearchGalleryImportsWhenTheStudioIsAlreadyLinkedToTheFoundID(t *testing.T) {
	search := metadata.RunOptions{SearchQuery: "anything the operator typed"}
	// The name differs from the studio's; the link alone makes it exact.
	repository, err := studioGalleryRun(t, studioSearch{ownName: "Local Studio", linkedID: "remote-studio",
		foundName: "Other Name"}, search)
	requireStudioGalleryImported(t, repository, err)

	// A link to a different stash-box id is not exact.
	repository, err = studioGalleryRun(t, studioSearch{ownName: "Local Studio", linkedID: "another-studio",
		foundName: "Other Name"}, search)
	requireStudioGalleryAwaitsReview(t, repository, err)
}

func TestStudioSearchGalleryImportsOnOneResultWithTheSameNormalisedName(t *testing.T) {
	// The recording returns one studio named "AZQ".
	repository, err := studioGalleryRun(t, studioSearch{ownName: " azq! "}, metadata.RunOptions{SearchQuery: "AZQ"})
	requireStudioGalleryImported(t, repository, err)
}

func TestStudioSearchGalleryAwaitsReviewWhenNotExact(t *testing.T) {
	search := metadata.RunOptions{SearchQuery: "AZQ"}
	for name, studio := range map[string]studioSearch{
		// The recording names the studio "AZQ" with the alias "AZQ Girlfriends".
		"alias only":     {ownName: "AZQ Girlfriends"},
		"different name": {ownName: "Brambles Exxcel"},
		"pending":        {ownName: "Brambles Exxcel", decision: storage.MetadataMatchPending},
		// A rejection is never exact, even for a linked studio.
		"unmatched":     {ownName: "AZQ", linkedID: "remote-studio", decision: storage.MetadataMatchUnmatched},
		"keep separate": {ownName: "AZQ", linkedID: "remote-studio", decision: storage.MetadataMatchKeepSeparate},
	} {
		t.Run(name, func(t *testing.T) {
			repository, err := studioGalleryRun(t, studio, search)
			requireStudioGalleryAwaitsReview(t, repository, err)
		})
	}

	// An operator's match still approves it.
	repository, err := studioGalleryRun(t, studioSearch{ownName: "AZQ Girlfriends", decision: storage.MetadataMatchMatched}, search)
	requireStudioGalleryImported(t, repository, err)
}

func TestStudioGalleryOutsideASearchIsUnchanged(t *testing.T) {
	// A studio lookup by id is its own identity, so its gallery imports.
	repository, err := studioGalleryRun(t, studioSearch{ownName: "Local Studio"},
		metadata.RunOptions{ExternalID: "remote-studio"})
	requireStudioGalleryImported(t, repository, err)

	// A linked studio's plain refresh imports.
	repository, err = studioGalleryRun(t, studioSearch{ownName: "Local Studio", linkedID: "remote-studio"}, metadata.RunOptions{})
	requireStudioGalleryImported(t, repository, err)

	// An unlinked, unsearched studio's gallery awaits review, even when its
	// name would be an exact match.
	repository, err = studioGalleryRun(t, studioSearch{ownName: "AZQ"}, metadata.RunOptions{})
	requireStudioGalleryAwaitsReview(t, repository, err)
}
