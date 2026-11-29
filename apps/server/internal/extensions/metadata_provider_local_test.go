package extensions

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func localNetworkManifest() Manifest {
	manifest := metadataFixtureManifest()
	manifest.HTTPBroker.AllowedHosts, manifest.HTTPBroker.ProviderEndpointHosts = nil, true
	manifest.HTTPBroker.AdministratorBaseURL, manifest.HTTPBroker.AdministratorBaseURLLocalNetwork = true, true
	return manifest
}

func TestLocalNetworkBaseURLNeedsTheManifestAndTheConfirmation(t *testing.T) {
	for _, test := range []struct {
		name          string
		manifestOptIn bool
		confirmed     bool
		reached       bool
	}{
		{"both", true, true, true},
		{"manifest only", true, false, false},
		{"confirmation only", false, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := localNetworkManifest()
			manifest.HTTPBroker.AdministratorBaseURLLocalNetwork = test.manifestOptIn
			fixture := newMetadataFixture(t, manifest, []Permission{PermissionHTTPFetch, PermissionProviderCredential})
			call := metadataCall("fetch", "remote-7", "row-secret")
			call.Request.Provider.Endpoint = "http://10.0.0.5:6969/app"
			call.ApprovedHosts = MetadataApprovedHosts{Endpoint: "10.0.0.5"}
			call.LocalNetwork = test.confirmed
			result, _ := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID, call)
			seen := fixture.seen()
			if test.reached != (len(seen) == 1) {
				t.Fatalf("requests = %#v, result = %#v", seen, result)
			}
			if test.reached && (seen[0].URL.String() != "http://10.0.0.5:6969/app/lookup/remote-7" ||
				seen[0].Header.Get("Authorization") != "Bearer row-secret") {
				t.Fatalf("unexpected request: %s %v", seen[0].URL, seen[0].Header)
			}
		})
	}
}

func TestManifestValidatesLocalNetworkAndConnectionOptions(t *testing.T) {
	if err := ValidateManifest(localNetworkManifest()); err != nil {
		t.Fatalf("local-network manifest refused: %v", err)
	}
	withOptions := metadataFixtureManifest()
	withOptions.ConnectionOptions = []ConnectionOption{{Key: "searchUpstream", Label: "Also search online", Description: "Sends titles."}}
	if err := ValidateManifest(withOptions); err != nil {
		t.Fatalf("connection options refused: %v", err)
	}
	refused := []func(*Manifest){
		func(m *Manifest) { m.HTTPBroker.AdministratorBaseURL = false },
		func(m *Manifest) { m.ConnectionOptions = []ConnectionOption{{Key: "Upper", Label: "x"}} },
		func(m *Manifest) { m.ConnectionOptions = []ConnectionOption{{Key: "ok", Label: ""}} },
		func(m *Manifest) { m.ConnectionOptions = []ConnectionOption{{Key: "ok", Label: "Line\nbreak"}} },
		func(m *Manifest) {
			m.ConnectionOptions = []ConnectionOption{{Key: "ok", Label: "a"}, {Key: "ok", Label: "b"}}
		},
		func(m *Manifest) {
			m.ConnectionOptions = []ConnectionOption{{Key: "ok", Label: "a"}}
			m.Resources, m.ResourceContracts = []string{"other"}, nil
		},
	}
	for index, change := range refused {
		manifest := localNetworkManifest()
		change(&manifest)
		if err := ValidateManifest(manifest); err == nil {
			t.Fatalf("refused case %d was accepted", index)
		}
	}
}

func TestConnectionOptionsReachThePluginOnlyWhenDeclared(t *testing.T) {
	manifest := metadataFixtureManifest()
	manifest.ConnectionOptions = []ConnectionOption{{Key: "searchUpstream", Label: "Also search online"}}
	fixture := newMetadataFixture(t, manifest, []Permission{PermissionHTTPFetch, PermissionProviderCredential})
	call := metadataCall("echo", "", "")
	call.Request.Provider.Options = map[string]bool{"searchUpstream": true, "undeclared": true}
	result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID, call)
	if err != nil || len(result.Claims) != 1 {
		t.Fatalf("echo failed: %#v %v", result, err)
	}
	evidence := string(result.Claims[0].Evidence)
	if !strings.Contains(evidence, `\"options\":{\"searchUpstream\":true}`) || strings.Contains(evidence, "undeclared") {
		t.Fatalf("options sent = %s", evidence)
	}
}

func TestMetadataResultLimitBoundsTheEnvelopeNotTheHTTPBudget(t *testing.T) {
	fixture := newMetadataFixture(t, metadataFixtureManifest(), []Permission{PermissionHTTPFetch, PermissionProviderCredential})
	call := metadataCall("echo", "", "")
	call.MaxResultBytes = 64
	if _, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID, call); !errors.Is(err, ErrMetadataProviderFailed) {
		t.Fatalf("an envelope over the result limit was accepted: %v", err)
	}
	call = metadataCall("fetch", "remote-7", "")
	call.MaxResultBytes = 1 << 20
	if result, err := fixture.registry.InvokeMetadataProvider(context.Background(), metadataFixtureID, call); err != nil ||
		result.Outcome != MetadataOutcomeMatched {
		t.Fatalf("fetch within the result limit failed: %#v %v", result, err)
	}
}
