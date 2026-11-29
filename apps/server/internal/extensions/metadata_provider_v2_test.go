package extensions

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// stashBoxStyleManifest serves both contracts and reaches the provider
// endpoint only through administrator-approved provider hosts.
func stashBoxStyleManifest(contracts ...string) Manifest {
	manifest := metadataFixtureManifest()
	manifest.ResourceContracts = map[string][]string{MetadataProviderResource: contracts}
	manifest.HTTPBroker.AllowedHosts = []string{}
	manifest.HTTPBroker.ProviderEndpointHosts = true
	return manifest
}

func stashBoxCall(name, externalID, credential string, approved MetadataApprovedHosts) MetadataProviderCall {
	call := metadataCall(name, externalID, credential)
	call.Request.Provider.Endpoint = "https://stash.example/graphql"
	call.ApprovedHosts = approved
	return call
}

func TestManifestDeclaresProviderEndpointHostsOnlyForMetadataProviders(t *testing.T) {
	t.Parallel()
	if err := ValidateManifest(stashBoxStyleManifest(MetadataProviderContract)); err != nil {
		t.Fatalf("a metadata provider without manifest hosts but with provider hosts was refused: %v", err)
	}
	other := stashBoxStyleManifest(MetadataProviderContract)
	other.Resources = []string{"other-resource"}
	other.ResourceContracts = nil
	if err := ValidateManifest(other); err == nil {
		t.Fatal("providerEndpointHosts was accepted outside the metadata provider resource")
	}
	empty := metadataFixtureManifest()
	empty.HTTPBroker.AllowedHosts = []string{}
	if err := ValidateManifest(empty); err == nil {
		t.Fatal("a broker declaration without any host source was accepted")
	}
}

func TestMetadataProviderReachesOnlyApprovedProviderHostsAndCredentialsOnlyTheEndpoint(t *testing.T) {
	fixture := newMetadataFixture(t, stashBoxStyleManifest(MetadataProviderContract),
		[]Permission{PermissionHTTPFetch, PermissionProviderCredential})
	approved := MetadataApprovedHosts{Endpoint: "stash.example", Images: []string{"images.stash.example"}}
	result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("fetch", "remote-7", "row-secret", approved))
	if err != nil || result.Outcome != MetadataOutcomeMatched {
		t.Fatalf("fetch through the approved endpoint host failed: %#v %v", result, err)
	}
	seen := fixture.seen()
	if len(seen) != 1 || seen[0].URL.Host != "stash.example" || seen[0].Header.Get("Authorization") != "Bearer row-secret" {
		t.Fatalf("the approved endpoint host did not receive the credential: %#v", seen)
	}

	unapproved, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("fetch", "remote-7", "row-secret", MetadataApprovedHosts{}))
	if err != nil || unapproved.Outcome != MetadataOutcomeFailed || len(fixture.seen()) != 1 {
		t.Fatalf("an unapproved endpoint host was reached: %#v %v", unapproved, err)
	}

	credentialed, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("image-host", "images.stash.example", "row-secret", approved))
	if err != nil || credentialed.Outcome != MetadataOutcomeFailed || len(fixture.seen()) != 1 {
		t.Fatalf("a credential was sent toward an image host: %#v %v", credentialed, err)
	}
	anonymous, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("image-host", "images.stash.example", "", approved))
	seen = fixture.seen()
	if err != nil || anonymous.Outcome != MetadataOutcomeMatched || len(seen) != 2 || seen[1].URL.Host != "images.stash.example" ||
		seen[1].Header.Get("Authorization") != "" {
		t.Fatalf("an approved image host was not reachable without credentials: %#v %v", anonymous, err)
	}
	stray, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("image-host", "cdn.attacker.example", "", approved))
	if err != nil || stray.Outcome != MetadataOutcomeFailed || len(fixture.seen()) != 2 {
		t.Fatalf("a host outside the approvals was reached: %#v %v", stray, err)
	}
}

func TestApprovedProviderHostsAreIgnoredWithoutTheManifestDeclaration(t *testing.T) {
	fixture := newMetadataFixture(t, metadataFixtureManifest(), []Permission{PermissionHTTPFetch, PermissionProviderCredential})
	result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
		stashBoxCall("fetch", "remote-7", "", MetadataApprovedHosts{Endpoint: "stash.example"}))
	if err != nil || result.Outcome != MetadataOutcomeFailed || len(fixture.seen()) != 0 {
		t.Fatalf("a manifest without providerEndpointHosts reached a provider host: %#v %v", result, err)
	}
	if plugin, _ := fixture.registry.MetadataProviderPlugin(context.Background(), metadataFixtureID); plugin.ProviderEndpointHosts {
		t.Fatalf("readiness reported provider hosts for a manifest that does not declare them: %#v", plugin)
	}
}

func TestMetadataFetchGoesOutUnderTheOldestDeclaredContract(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		contracts []string
		want      string
	}{
		{[]string{MetadataProviderContract, MetadataProviderContractV2}, MetadataProviderContract},
		{[]string{MetadataProviderContractV2}, MetadataProviderContractV2},
	} {
		fixture := newMetadataFixture(t, stashBoxStyleManifest(test.contracts...), []Permission{PermissionHTTPFetch})
		plugin, err := fixture.registry.MetadataProviderPlugin(context.Background(), metadataFixtureID)
		if err != nil || plugin.State != MetadataPluginReady || !plugin.ProviderEndpointHosts ||
			strings.Join(plugin.Contracts, ",") != strings.Join(test.contracts, ",") {
			t.Fatalf("%v: plugin was not ready with its contracts: %#v %v", test.contracts, plugin, err)
		}
		result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
			stashBoxCall("echo", "", "", MetadataApprovedHosts{}))
		if err != nil || result.Outcome != MetadataOutcomeMatched ||
			!strings.Contains(string(result.Claims[0].Evidence), `\"contract\":\"`+test.want+`\"`) {
			t.Fatalf("%v: fetch was not sent under %s: %#v %v", test.contracts, test.want, result, err)
		}
		if _, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
			stashBoxCall("drift", "", "", MetadataApprovedHosts{})); !errors.Is(err, ErrMetadataProviderFailed) {
			t.Fatalf("%v: an answer under another contract was accepted: %v", test.contracts, err)
		}
	}
}

func candidateImagesCall(externalID string, approved MetadataApprovedHosts) MetadataCandidateImagesCall {
	return MetadataCandidateImagesCall{Credential: "row-secret", ApprovedHosts: approved,
		Provider:  MetadataFetchProvider{Key: "fixture", Endpoint: "https://stash.example/graphql", AllowedFields: []string{"images"}},
		Candidate: MetadataCandidate{Kind: "performer", ExternalID: externalID}}
}

func TestCandidateImagesResolvesReviewImagesOverV2Only(t *testing.T) {
	fixture := newMetadataFixture(t, stashBoxStyleManifest(MetadataProviderContract, MetadataProviderContractV2),
		[]Permission{PermissionHTTPFetch, PermissionProviderCredential})
	fixture.respond = func(*http.Request) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(`{"url":"https://images.stash.example/p.jpg"}`))}
	}
	approved := MetadataApprovedHosts{Endpoint: "stash.example", Images: []string{"images.stash.example"}}
	result, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID,
		candidateImagesCall("portrait", approved))
	if err != nil || result.Outcome != MetadataOutcomeMatched || len(result.Images) != 1 ||
		result.Images[0] != (MetadataCandidateImage{URL: "https://images.stash.example/p.jpg", Width: 600, Height: 900}) ||
		result.Requests != 1 || result.Plugin.ID != metadataFixtureID {
		t.Fatalf("candidate images were not resolved: %#v %v", result, err)
	}
	seen := fixture.seen()
	if len(seen) != 1 || seen[0].URL.String() != "https://stash.example/graphql/performer/portrait" ||
		seen[0].Header.Get("Authorization") != "Bearer row-secret" {
		t.Fatalf("the detail lookup did not go to the approved endpoint with the credential: %#v", seen)
	}
	none, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID,
		candidateImagesCall("none", approved))
	if err != nil || none.Outcome != MetadataOutcomeNoMatch || none.Images != nil {
		t.Fatalf("no-match was not returned: %#v %v", none, err)
	}
	limited, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID,
		candidateImagesCall("limited", approved))
	if err != nil || limited.Outcome != MetadataOutcomeFailed || limited.Failure.Code != "rate_limited" ||
		limited.Failure.RetryAfterSeconds != 5 {
		t.Fatalf("a plugin-reported failure was not returned: %#v %v", limited, err)
	}
	for _, name := range []string{"insecure", "negative", "many", "unknown-field"} {
		if _, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID,
			candidateImagesCall(name, approved)); !errors.Is(err, ErrMetadataProviderFailed) {
			t.Fatalf("%s answer was accepted: %v", name, err)
		}
	}
	for _, invalid := range []MetadataCandidate{{Kind: "Performer", ExternalID: "x"}, {Kind: "performer"},
		{Kind: "performer", ExternalID: strings.Repeat("x", 192)}} {
		call := candidateImagesCall("none", approved)
		call.Candidate = invalid
		if _, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID, call); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid candidate %#v was accepted: %v", invalid, err)
		}
	}
}

func TestCandidateImagesRequiresAnUpgradeFromAV1OnlyProvider(t *testing.T) {
	t.Parallel()
	fixture := newMetadataFixture(t, stashBoxStyleManifest(MetadataProviderContract), []Permission{PermissionHTTPFetch})
	_, err := fixture.registry.InvokeMetadataCandidateImages(context.Background(), metadataFixtureID,
		candidateImagesCall("portrait", MetadataApprovedHosts{Endpoint: "stash.example"}))
	if !errors.Is(err, ErrMetadataProviderUpgradeRequired) || !errors.Is(err, ErrMetadataProviderUnavailable) ||
		len(fixture.seen()) != 0 {
		t.Fatalf("a v1-only provider was asked for candidate images: %v", err)
	}
}

func TestMetadataProviderKeepsOneWorkspaceAcrossBrokerRoundsOfOneInvocation(t *testing.T) {
	t.Parallel()
	fixture := newMetadataFixture(t, metadataFixtureManifest(), []Permission{PermissionHTTPFetch})
	for _, remembered := range []string{"first", "second"} {
		result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID,
			metadataCall("scratch", remembered, ""))
		if err != nil || result.Outcome != MetadataOutcomeMatched || string(result.Claims[0].Value) != `"`+remembered+`"` {
			t.Fatalf("scratch state did not survive the broker round or leaked between invocations: %#v %v", result, err)
		}
	}
	if len(fixture.seen()) != 2 {
		t.Fatalf("each invocation should make one brokered request: %d", len(fixture.seen()))
	}
}
