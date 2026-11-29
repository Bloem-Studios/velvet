package metadata_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// These tests pin, through Service.Run, how a run enters Match Review: the
// search request flag, the plugin candidates outcome, the gallery approval
// gate, the stash-box studio-search candidate and operator rejections on
// later runs. They also pin that Match Review and the Provider Hold stay
// apart: a held provider records no candidate, and awaiting review never
// extends the hold.

// reviewGateRepository records every candidate write and decision lookup,
// answers decisions per external ID, and keeps the Provider Hold so a test
// can see whether a run extended it.
type reviewGateRepository struct {
	*providerRepositoryStub
	recorded    []recordedCandidates
	decisions   map[string]string
	lookups     []string
	decisionErr error
	recordErr   error
	holdUntil   time.Time
	extended    []time.Time
}

type recordedCandidates struct {
	kind       string
	candidates []storage.MetadataMatchCandidateInput
}

func reviewGate(stub *providerRepositoryStub) *reviewGateRepository {
	return &reviewGateRepository{providerRepositoryStub: stub, decisions: map[string]string{}}
}

func (repository *reviewGateRepository) UpsertMetadataMatchCandidates(_ context.Context, _, _, kind string,
	values []storage.MetadataMatchCandidateInput, _ time.Time) ([]storage.MetadataMatchCandidate, error) {
	repository.recorded = append(repository.recorded, recordedCandidates{kind: kind,
		candidates: append([]storage.MetadataMatchCandidateInput(nil), values...)})
	return nil, repository.recordErr
}

func (repository *reviewGateRepository) GetMetadataMatchDecision(_ context.Context, _, _, externalID string) (string, error) {
	repository.lookups = append(repository.lookups, externalID)
	return repository.decisions[externalID], repository.decisionErr
}

func (repository *reviewGateRepository) MetadataProviderHold(context.Context, string) (time.Time, error) {
	return repository.holdUntil, nil
}

func (repository *reviewGateRepository) ExtendMetadataProviderHold(_ context.Context, _ string, until time.Time) (time.Time, error) {
	repository.extended = append(repository.extended, until)
	if until.After(repository.holdUntil) {
		repository.holdUntil = until
	}
	return repository.holdUntil, nil
}

func (repository *reviewGateRepository) recordedIDs() []string {
	ids := []string{}
	for _, write := range repository.recorded {
		for _, candidate := range write.candidates {
			ids = append(ids, write.kind+":"+candidate.ExternalID)
		}
	}
	return ids
}

func requireRunFailure(t *testing.T, err error, code, outcome string) {
	t.Helper()
	if !hasFailureCode(err, code) {
		t.Fatalf("run failed with %v, want code %s", err, code)
	}
	if outcome != "" {
		if got := metadata.ClassifyRunFailure(err, metadata.RefreshDiscovery, time.Now()).Outcome; got != outcome {
			t.Fatalf("%s classified as outcome %q, want %q", code, got, outcome)
		}
	}
}

func fixtureAliasClaim(externalID string) extensions.MetadataFetchClaim {
	return extensions.MetadataFetchClaim{Field: "external_alias",
		Value:    json.RawMessage(`{"namespace":"fixture","externalId":"` + externalID + `"}`),
		Evidence: json.RawMessage(`{}`), Confidence: 1, Authority: 50}
}

// Rule 1: only a search asks the plugin to hold its results for review.
func TestMatchReviewGateOnlyASearchAsksThePluginToHold(t *testing.T) {
	for _, tc := range []struct {
		name     string
		options  metadata.RunOptions
		holds    bool
		external string
		entity   string
	}{
		{name: "refresh", holds: false, external: "remote-1", entity: "Scene title"},
		{name: "search", options: metadata.RunOptions{SearchQuery: "Pool Scene"}, holds: true, entity: "Pool Scene"},
		{name: "external id", options: metadata.RunOptions{ExternalID: "remote-2"}, holds: false, external: "remote-2",
			entity: "Scene title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repository := reviewGate(pluginRepository())
			plugins := readyPlugin()
			plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeMatched,
				Claims: []extensions.MetadataFetchClaim{fixtureAliasClaim("remote-1")}}
			service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
			if _, err := service.RunWithOptions(context.Background(), "provider-1", "scene-1", "operator-1",
				tc.options); err != nil {
				t.Fatal(err)
			}
			request := plugins.calls[0].Request
			if request.HoldForReview != tc.holds || request.Entity.ExternalID != tc.external ||
				request.Entity.Name != tc.entity {
				t.Fatalf("plugin request = hold %t, external %q, name %q", request.HoldForReview,
					request.Entity.ExternalID, request.Entity.Name)
			}
		})
	}
}

// Rule 2: a plugin's candidates are recorded for review, never applied, and
// the run awaits Match Review without extending the Provider Hold.
func TestMatchReviewGateRecordsPluginCandidatesAndAwaitsReview(t *testing.T) {
	repository := reviewGate(pluginRepository())
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeCandidates,
		Candidates: []extensions.MetadataFetchCandidate{
			{ExternalID: "candidate-a", DisplayName: "A", Evidence: json.RawMessage(`{"score":1}`)},
			{ExternalID: "candidate-b", DisplayName: "B", Evidence: json.RawMessage(`{"score":0.5}`)},
		}}
	service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, err := service.RunWithOptions(context.Background(), "provider-1", "scene-1", "operator-1",
		metadata.RunOptions{SearchQuery: "Pool Scene"})
	requireRunFailure(t, err, "match_review_required", "review_required")
	if !errors.Is(err, metadata.ErrAmbiguousMatch) {
		t.Fatalf("awaiting review is not ErrAmbiguousMatch: %v", err)
	}
	if got := strings.Join(repository.recordedIDs(), ","); got != "scene:candidate-a,scene:candidate-b" ||
		len(repository.recorded) != 1 {
		t.Fatalf("recorded candidates = %v in %d writes", got, len(repository.recorded))
	}
	if !strings.Contains(string(repository.recorded[0].candidates[0].EvidenceJSON), `"sourceEvidence":{"score":1}`) {
		t.Fatalf("candidate evidence lost the plugin's evidence: %s", repository.recorded[0].candidates[0].EvidenceJSON)
	}
	if len(repository.claims) != 0 || len(repository.lookups) != 0 || len(repository.extended) != 0 {
		t.Fatalf("awaiting review applied %v, looked up %v or extended the hold %v", repository.claims,
			repository.lookups, repository.extended)
	}

	repository = reviewGate(pluginRepository())
	repository.recordErr = errors.New("database unavailable")
	service = metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, err = service.Run(context.Background(), "provider-1", "scene-1", "operator-1")
	requireRunFailure(t, err, "match_review_record_failed", "")
}

// A held provider is never asked, so it records no candidate.
func TestMatchReviewGateHeldProviderRecordsNoCandidate(t *testing.T) {
	repository := reviewGate(pluginRepository())
	repository.holdUntil = time.Now().Add(time.Hour)
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeCandidates,
		Candidates: []extensions.MetadataFetchCandidate{{ExternalID: "candidate-a", DisplayName: "A",
			Evidence: json.RawMessage(`{}`)}}}
	service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, err := service.RunWithOptions(context.Background(), "provider-1", "scene-1", "operator-1",
		metadata.RunOptions{SearchQuery: "Pool Scene"})
	requireRunFailure(t, err, "rate_limited", "")
	if len(plugins.calls) != 0 || len(repository.recorded) != 0 || len(repository.extended) != 0 {
		t.Fatalf("a held provider was asked (%d) or recorded %v or extended %v", len(plugins.calls),
			repository.recordedIDs(), repository.extended)
	}
}

// Rule 3: a gallery-importing provider's performer gallery from an unlinked
// identity awaits review until the operator matches that identity.
func TestMatchReviewGateHoldsAnUnapprovedPerformerGallery(t *testing.T) {
	run := func(t *testing.T, repository *reviewGateRepository) error {
		t.Helper()
		service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{},
			Plugins: recordedStashBox(t, "performer-merged-identity-with-images")})
		_, err := service.Run(context.Background(), "provider-1", "performer-1", "operator-1")
		return err
	}
	unlinked := func() *reviewGateRepository {
		return reviewGate(stashBoxPluginRepository(catalogEntity("performer-1", storage.CatalogEntityPerformer, "Old Name"),
			"external_alias", "name", "images", "performer_image_set"))
	}

	repository := unlinked()
	requireRunFailure(t, run(t, repository), "match_review_required", "review_required")
	if got := strings.Join(repository.recordedIDs(), ","); got != "performer:new-id" {
		t.Fatalf("recorded candidates = %v", got)
	}
	evidence := string(repository.recorded[0].candidates[0].EvidenceJSON)
	if repository.recorded[0].candidates[0].DisplayName != "Old Name" || !strings.Contains(evidence, `"images":[`) {
		t.Fatalf("performer candidate = %#v", repository.recorded[0].candidates[0])
	}
	if len(repository.claims) != 0 || slices.Compact(repository.lookups)[0] != "new-id" || len(repository.extended) != 0 {
		t.Fatalf("an unapproved gallery applied %v, looked up %v, extended %v", repository.claims, repository.lookups,
			repository.extended)
	}

	// An unmatched or keep-separate gallery identity stays in review: the
	// gallery gate comes before the rejection check.
	for _, decision := range []string{storage.MetadataMatchUnmatched, storage.MetadataMatchKeepSeparate,
		storage.MetadataMatchPending} {
		repository = unlinked()
		repository.decisions["new-id"] = decision
		requireRunFailure(t, run(t, repository), "match_review_required", "")
	}

	repository = unlinked()
	repository.decisions["new-id"] = storage.MetadataMatchMatched
	if err := run(t, repository); err != nil || len(repository.recorded) != 0 || len(repository.claims) == 0 {
		t.Fatalf("a matched gallery identity did not apply: %v, recorded %v", err, repository.recordedIDs())
	}

	repository = reviewGate(stashBoxPluginRepository(catalogEntity("performer-1", storage.CatalogEntityPerformer, "Old Name",
		storage.CatalogEntityAlias{Namespace: "stashdb", ExternalID: "new-id"}),
		"external_alias", "name", "images", "performer_image_set"))
	if err := run(t, repository); err != nil || len(repository.recorded) != 0 || len(repository.claims) == 0 {
		t.Fatalf("a linked performer's gallery did not apply: %v, recorded %v", err, repository.recordedIDs())
	}

	repository = unlinked()
	repository.decisionErr = errors.New("database unavailable")
	requireRunFailure(t, run(t, repository), "match_decision_unavailable", "")

	repository = unlinked()
	repository.recordErr = errors.New("database unavailable")
	requireRunFailure(t, run(t, repository), "match_review_record_failed", "")
	if len(repository.claims) != 0 {
		t.Fatalf("a failed candidate write applied claims: %v", repository.claims)
	}
}

// Rule 4: a stash-box studio search that is not an
// exact match records the studio as a candidate and awaits Match Review
// without applying claims. The exact-match cases are in
// match_review_studio_exact_test.go.
func TestMatchReviewGateStudioSearchRecordsACandidateAndAwaitsReview(t *testing.T) {
	run := func(t *testing.T, repository *reviewGateRepository, options metadata.RunOptions) (metadata.RunResult, error) {
		t.Helper()
		service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{value: "stash-box-secret"},
			Plugins: recordedStashBox(t, "studio-manual-search-then-detail")})
		return service.RunWithOptions(context.Background(), "provider-1", "studio-1", "operator-1", options)
	}
	studio := func() *reviewGateRepository {
		return reviewGate(stashBoxPluginRepository(catalogEntity("studio-1", storage.CatalogEntityStudio, "AZQ Girlfriends"),
			"external_alias", "name", "aliases", "urls", "images"))
	}

	repository := studio()
	_, err := run(t, repository, metadata.RunOptions{SearchQuery: "AZQ"})
	requireRunFailure(t, err, "match_review_required", "")
	if len(repository.claims) != 0 {
		t.Fatalf("a non-exact studio search applied %d claims", len(repository.claims))
	}
	if got := strings.Join(repository.recordedIDs(), ","); got != "studio:remote-studio" {
		t.Fatalf("studio search recorded %v", got)
	}
	candidate := repository.recorded[0].candidates[0]
	if candidate.DisplayName != "AZQ" || !strings.Contains(string(candidate.EvidenceJSON), `"urls":[`) {
		t.Fatalf("studio candidate = %#v", candidate)
	}
	if len(repository.extended) != 0 {
		t.Fatalf("studio search extended the Provider Hold: %v", repository.extended)
	}

	// The candidate is recorded before an operator's rejection stops the run.
	repository = studio()
	repository.decisions["remote-studio"] = storage.MetadataMatchUnmatched
	_, err = run(t, repository, metadata.RunOptions{SearchQuery: "AZQ"})
	requireRunFailure(t, err, "match_rejected_by_operator", "match_rejected")
	if got := strings.Join(repository.recordedIDs(), ","); got != "studio:remote-studio" || len(repository.claims) != 0 {
		t.Fatalf("rejected studio search recorded %v and applied %d claims", got, len(repository.claims))
	}

	repository = studio()
	repository.recordErr = errors.New("database unavailable")
	_, err = run(t, repository, metadata.RunOptions{SearchQuery: "AZQ"})
	requireRunFailure(t, err, "match_review_record_failed", "")
	if len(repository.claims) != 0 {
		t.Fatalf("a failed studio candidate write applied claims: %d", len(repository.claims))
	}

	// Without a search the studio is applied and records no candidate.
	repository = studio()
	if _, err := run(t, repository, metadata.RunOptions{ExternalID: "remote-studio"}); err != nil ||
		len(repository.recorded) != 0 || len(repository.claims) != 5 {
		t.Fatalf("studio lookup recorded %v, applied %d: %v", repository.recordedIDs(), len(repository.claims), err)
	}
}

// Rule 5: an operator's unmatched or keep-separate decision fails later runs
// that return that identity; other decisions let the claims apply.
func TestMatchReviewGateHonoursOperatorRejections(t *testing.T) {
	run := func(t *testing.T, repository *reviewGateRepository, claims ...extensions.MetadataFetchClaim) error {
		t.Helper()
		plugins := readyPlugin()
		plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeMatched, Claims: claims}
		service := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
		_, err := service.Run(context.Background(), "provider-1", "scene-1", "operator-1")
		return err
	}
	for _, decision := range []string{storage.MetadataMatchUnmatched, storage.MetadataMatchKeepSeparate} {
		repository := reviewGate(pluginRepository())
		repository.decisions["remote-2"] = decision
		err := run(t, repository, fixtureAliasClaim("remote-1"), fixtureAliasClaim("remote-2"))
		requireRunFailure(t, err, "match_rejected_by_operator", "match_rejected")
		if !errors.Is(err, metadata.ErrAmbiguousMatch) || len(repository.claims) != 0 || len(repository.recorded) != 0 ||
			strings.Join(repository.lookups, ",") != "remote-1,remote-2" || len(repository.extended) != 0 {
			t.Fatalf("%s: applied %v, recorded %v, looked up %v, extended %v", decision, repository.claims,
				repository.recordedIDs(), repository.lookups, repository.extended)
		}
	}
	for _, decision := range []string{"", storage.MetadataMatchPending, storage.MetadataMatchMatched} {
		repository := reviewGate(pluginRepository())
		repository.decisions["remote-1"] = decision
		if err := run(t, repository, fixtureAliasClaim("remote-1")); err != nil || len(repository.claims) != 1 {
			t.Fatalf("decision %q stopped the run: %v", decision, err)
		}
	}

	repository := reviewGate(pluginRepository())
	repository.decisionErr = errors.New("database unavailable")
	requireRunFailure(t, run(t, repository, fixtureAliasClaim("remote-1")), "match_decision_unavailable", "")

	repository = reviewGate(pluginRepository())
	malformed := fixtureAliasClaim("remote-1")
	malformed.Value = json.RawMessage(`{"namespace":"fixture","externalId":7}`)
	requireRunFailure(t, run(t, repository, malformed), "invalid_alias", "")
}
