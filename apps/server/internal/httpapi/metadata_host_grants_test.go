package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestAdministratorsApproveProviderHostsAsGrants(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(context.Background(), storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "custom-box", Name: "Custom stash-box", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
		Endpoint: "https://box.example.org/graphql", ImageHosts: []string{"img.example.org"},
		AllowedFields: []string{"external_alias"}})
	if err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit:    database,
		Metadata: database,
		MetadataSetup: &pluginStatusSetupStub{states: map[string]extensions.MetadataProviderPlugin{
			storage.MetadataStashBoxPluginID: {ID: storage.MetadataStashBoxPluginID, Version: "0.0.0",
				State: extensions.MetadataPluginReady, ProviderEndpointHosts: true,
				Contracts: []string{extensions.MetadataProviderContract, extensions.MetadataProviderContractV2}},
		}},
		Entities: database,
	})
	routes := handler.Routes()
	base := "/api/v1/libraries/" + library.ID + "/metadata/providers"
	grants := func(value map[string]any) string {
		result := ""
		for _, item := range value["hostGrants"].([]any) {
			grant := item.(map[string]any)
			result += fmt.Sprintf("%s:%s:%v:%v;", grant["role"], grant["host"], grant["approved"], grant["approvedBy"])
		}
		return result
	}
	listed := performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusOK)
	first := listed["items"].([]any)[0].(map[string]any)
	plugin := first["plugin"].(map[string]any)
	if grants(first) != "endpoint:box.example.org:false:<nil>;image:img.example.org:false:<nil>;" ||
		plugin["providerEndpointHosts"] != true || fmt.Sprint(plugin["contracts"]) != "[metadata-provider.v1 metadata-provider.v2]" {
		t.Fatalf("a custom endpoint was not shown as awaiting approval: %#v", first)
	}
	approved := performJSONRequest(t, routes, http.MethodPut, base+"/"+provider.ID+"/host-approvals",
		map[string]any{"hosts": []string{"box.example.org"}}, http.StatusOK)
	if grants(approved) != "endpoint:box.example.org:true:metadata-admin;image:img.example.org:false:<nil>;" {
		t.Fatalf("the approval was not shown as a grant: %#v", approved["hostGrants"])
	}
	performJSONRequest(t, routes, http.MethodPut, base+"/"+provider.ID+"/host-approvals",
		map[string]any{"hosts": []string{"attacker.example.org"}}, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/libraries/"+library.ID+"/metadata/providers/"+
		"00000000-0000-4000-8000-000000000099/host-approvals", map[string]any{"hosts": []string{}}, http.StatusNotFound)
	events, err := database.ListMetadataProviderEvents(context.Background(), provider.ID, 10)
	if err != nil || len(events) == 0 || events[0].Action != storage.MetadataProviderHostsApproved || events[0].Actor != "metadata-admin" {
		t.Fatalf("the approval was not audited: %#v %v", events, err)
	}
}

func TestMetadataMatchCandidateImageReportsAPluginThatMustBeUpgraded(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(context.Background(), storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1", AllowedFields: []string{"name"}})
	if err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: database, Metadata: database, Entities: database,
		MatchReview: &matchReviewStub{err: metadataservice.ErrPluginUpgradeRequired},
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/libraries/"+library.ID+"/metadata/providers/"+
		provider.ID+"/matches/00000000-0000-4000-8000-000000000098/image", nil)
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "metadata_plugin_upgrade_required") {
		t.Fatalf("upgrade required was not reported: %d %s", response.Code, response.Body.String())
	}
}
