package metadata_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// These tests pin that a stash-box studio search
// applies its claims only on an exact match, and otherwise awaits Match
// Review.

// studioSearch is one stash-box studio search: the Velvet studio's own name
// and aliases, and what the provider returned for it.
type studioSearch struct {
	ownName string
	// linkedID, when set, is the studio's existing stashdb alias.
	linkedID string
	// foundName replaces the recorded name claim; resultCount replaces the
	// recorded candidate count. Zero values keep the recording.
	foundName   string
	resultCount int
	// decision is the operator's decision on the found studio.
	decision string
}

func (search studioSearch) run(t *testing.T) (*reviewGateRepository, error) {
	t.Helper()
	var aliases []storage.CatalogEntityAlias
	if search.linkedID != "" {
		aliases = append(aliases, storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: search.linkedID})
	}
	plugins := recordedStashBox(t, "studio-manual-search-then-detail")
	for index := range plugins.result.Claims {
		claim := &plugins.result.Claims[index]
		if claim.Field == "name" && search.foundName != "" {
			claim.Value, _ = json.Marshal(search.foundName)
		}
		if search.resultCount != 0 {
			var evidence map[string]any
			if err := json.Unmarshal(claim.Evidence, &evidence); err != nil {
				t.Fatalf("recorded evidence: %v", err)
			}
			evidence["candidateCount"] = search.resultCount
			claim.Evidence, _ = json.Marshal(evidence)
		}
	}
	repository := reviewGate(stashBoxPluginRepository(
		catalogEntity("studio-1", storage.CatalogEntityStudio, search.ownName, aliases...),
		"external_alias", "name", "aliases", "urls", "images"))
	if search.decision != "" {
		repository.decisions["remote-studio"] = search.decision
	}
	service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{value: "stash-box-secret"}, Plugins: plugins})
	_, err := service.RunWithOptions(context.Background(), "provider-1", "studio-1", "operator-1",
		metadata.RunOptions{SearchQuery: "anything the operator typed"})
	return repository, err
}

func requireStudioApplied(t *testing.T, repository *reviewGateRepository, err error) {
	t.Helper()
	if err != nil || len(repository.claims) != 5 {
		t.Fatalf("exact studio search did not apply: err=%v claims=%d", err, len(repository.claims))
	}
	if len(repository.extended) != 0 {
		t.Fatalf("studio search extended the Provider Hold: %v", repository.extended)
	}
}

func requireStudioAwaitsReview(t *testing.T, repository *reviewGateRepository, err error) {
	t.Helper()
	requireRunFailure(t, err, "match_review_required", "")
	if len(repository.claims) != 0 {
		t.Fatalf("a non-exact studio search applied %d claims", len(repository.claims))
	}
	if got := strings.Join(repository.recordedIDs(), ","); got != "studio:remote-studio" {
		t.Fatalf("studio search recorded %q, want the found studio as a candidate", got)
	}
}

func TestStudioSearchAppliesWhenTheStudioIsAlreadyLinkedToTheFoundID(t *testing.T) {
	// The name differs and the provider returned several studios; the link
	// alone makes it exact.
	repository, err := studioSearch{ownName: "Local Studio", linkedID: "remote-studio", foundName: "Other Name",
		resultCount: 3}.run(t)
	requireStudioApplied(t, repository, err)

	// A link to a different stash-box id doesn't make the found studio exact.
	repository, err = studioSearch{ownName: "Local Studio", linkedID: "another-studio"}.run(t)
	requireStudioAwaitsReview(t, repository, err)
}

func TestStudioSearchAppliesWhenAStashImportLinkedTheFoundID(t *testing.T) {
	// A Stash import records the studio's stash-box id under the endpoint's
	// namespace. For the provider on that endpoint it counts as linked,
	// so the search is exact.
	run := func(namespace string) (*reviewGateRepository, error) {
		plugins := recordedStashBox(t, "studio-manual-search-then-detail")
		repository := reviewGate(stashBoxPluginRepository(
			catalogEntity("studio-1", storage.CatalogEntityStudio, "Local Studio",
				storage.CatalogEntityAlias{Namespace: namespace, ExternalID: "remote-studio"}),
			"external_alias", "name", "aliases", "urls", "images"))
		service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{value: "stash-box-secret"}, Plugins: plugins})
		_, err := service.RunWithOptions(context.Background(), "provider-1", "studio-1", "operator-1",
			metadata.RunOptions{SearchQuery: "anything the operator typed"})
		return repository, err
	}
	repository, err := run("stash-box:stashdb.org:studio")
	requireStudioApplied(t, repository, err)

	// Another endpoint's import doesn't link it.
	repository, err = run("stash-box:fansdb.cc:studio")
	requireStudioAwaitsReview(t, repository, err)
}

func TestStudioSearchAppliesOnOneResultWithTheSameNormalisedName(t *testing.T) {
	// The search compares names on the shared match key and nothing
	// looser.
	for _, tc := range []struct{ own, found string }{
		{"Brambles Exxcel", "BRAMBLES EXXCEL!"},
		{"  AZQ   Girlfriends ", "azq girlfriends"},
		{"Don’t Bend Me", "Don't Bend Me"},
		{"Fumes.test", "FUMES.TEST."},
		{"Tuxly & Vesta", "Tuxly and Vesta"},
		{"Ｂｌａｎｋｅｔ – Raw", "blanket - raw"},
	} {
		repository, err := studioSearch{ownName: tc.own, foundName: tc.found, resultCount: 1}.run(t)
		if err != nil || len(repository.claims) != 5 {
			t.Fatalf("%q vs %q did not apply: err=%v claims=%d", tc.own, tc.found, err, len(repository.claims))
		}
	}
}

func TestStudioSearchAwaitsReviewWhenNotExact(t *testing.T) {
	for name, search := range map[string]studioSearch{
		// The recording names the studio "AZQ" with the alias "AZQ Girlfriends".
		"alias only":     {ownName: "AZQ Girlfriends"},
		"several":        {ownName: "AZQ Girlfriends", foundName: "azq girlfriends", resultCount: 2},
		"different name": {ownName: "Brambles Exxcel", foundName: "Brambles", resultCount: 1},
		// The match key keeps apostrophes, inner dots and dashes.
		"apostrophe dropped": {ownName: "Dont Bend Me", foundName: "Don't Bend Me", resultCount: 1},
		"inner dot":          {ownName: "Fumes.test", foundName: "FUMES TEST", resultCount: 1},
		"dash for space":     {ownName: "Brambles Exxcel", foundName: "brambles-exxcel!", resultCount: 1},
		"initials":           {ownName: "AJ", foundName: "A.J.", resultCount: 1},
		"empty name":         {ownName: "!!!", foundName: "???", resultCount: 1},
		"pending":            {ownName: "Brambles Exxcel", foundName: "Brambles", resultCount: 1, decision: storage.MetadataMatchPending},
	} {
		t.Run(name, func(t *testing.T) {
			repository, err := search.run(t)
			requireStudioAwaitsReview(t, repository, err)
			if len(repository.extended) != 0 {
				t.Fatalf("awaiting review extended the Provider Hold: %v", repository.extended)
			}
		})
	}
}

func TestStudioSearchRunsAfterAMatchedDecisionApply(t *testing.T) {
	search := studioSearch{ownName: "AZQ Girlfriends"}
	repository, err := search.run(t)
	requireStudioAwaitsReview(t, repository, err)

	search.decision = storage.MetadataMatchMatched
	repository, err = search.run(t)
	requireStudioApplied(t, repository, err)

	for _, rejection := range []string{storage.MetadataMatchUnmatched, storage.MetadataMatchKeepSeparate} {
		search.decision = rejection
		repository, err = search.run(t)
		requireRunFailure(t, err, "match_rejected_by_operator", "match_rejected")
		if len(repository.claims) != 0 {
			t.Fatalf("%s applied %d claims", rejection, len(repository.claims))
		}
	}
}
