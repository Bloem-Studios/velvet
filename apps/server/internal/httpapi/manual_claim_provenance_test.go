package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Claims sent with entity creation are manual: Core stamps when they were
// observed and refuses a claim naming a provider configured in the library,
// because such a claim would resolve as that provider's. Manual values belong
// in overrides.
func TestEntityCreationClaimsHaveCoreOwnedProvenance(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	accepted := time.Now().UTC()
	if _, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "tmdb-a22", Name: "TMDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTMDBPluginID,
		ContentProfile: storage.MetadataContentProfileGeneral, TermsAcceptedAt: &accepted,
		AllowedFields: []string{"external_alias", "name"}}); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "manual-claim-admin", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database, Metadata: database, Catalog: catalogread.New(database),
	}).Routes()
	entities := "/api/v1/libraries/" + library.ID + "/entities"
	claim := func(provider string, observedAt any) map[string]any {
		value := map[string]any{"field": "name", "value": "Manual " + provider, "provider": provider,
			"providerVersion": "1", "evidence": map[string]any{}, "confidence": 1, "authority": 90}
		if observedAt != nil {
			value["observedAt"] = observedAt
		}
		return value
	}
	performer := func(name string, claims ...map[string]any) map[string]any {
		return map[string]any{"kind": "performer", "name": name, "metadataClaims": claims}
	}

	for _, provider := range []string{"tmdb-a22", " tmdb-a22 "} {
		status, body := postCatalogJSON(t, routes, entities, performer("Configured key "+provider,
			claim(provider, time.Now().UTC().Format(time.RFC3339))))
		if status == http.StatusCreated {
			id := body["id"].(string)
			resolution := performJSONRequest(t, routes, http.MethodGet, entities+"/"+id+"/metadata?field=name",
				nil, http.StatusOK)["resolution"]
			t.Fatalf("a created claim naming %q resolves as the configured provider's: %v", provider, resolution)
		}
		if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != "invalid_catalog_request" {
			t.Fatalf("claim naming configured provider %q: %d %v", provider, status, body)
		}
	}

	status, body := postCatalogJSON(t, routes, entities+"/bulk", map[string]any{"items": []any{
		performer("Bulk manual"), performer("Bulk configured", claim("tmdb-a22", nil))}})
	if status != http.StatusBadRequest || body["error"].(map[string]any)["code"] != "invalid_catalog_request" {
		t.Fatalf("bulk claim naming a configured provider: %d %v", status, body)
	}
	page, err := database.ListCatalogEntitiesPage(ctx, storage.ListCatalogEntitiesPageParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Query: "Bulk", Limit: 10})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("a refused bulk create must create nothing: %#v, %v", page.Items, err)
	}

	before := time.Now().UTC().Truncate(time.Second)
	created := performJSONRequest(t, routes, http.MethodPost, entities, performer("Imported notes",
		claim("imported-notes", "2020-01-15T09:30:00Z"), claim("unstamped-notes", nil)), http.StatusCreated)
	after := time.Now().UTC().Add(time.Second)
	graph := performJSONRequest(t, routes, http.MethodGet, entities+"/"+created["id"].(string), nil, http.StatusOK)
	claims := graph["metadataClaims"].([]any)
	if len(claims) != 2 {
		t.Fatalf("manual claims: %#v", claims)
	}
	for _, item := range claims {
		stored := item.(map[string]any)
		observed, err := time.Parse(time.RFC3339Nano, stored["observedAt"].(string))
		if err != nil || observed.Before(before) || observed.After(after) {
			t.Fatalf("Core must stamp observedAt at creation, got %v (%v)", stored["observedAt"], err)
		}
		if stored["status"] != string(storage.MetadataClaimNoProvider) {
			t.Fatalf("a manual claim names no configured provider: %#v", stored)
		}
	}
}

func postCatalogJSON(t *testing.T, handler http.Handler, target string, body any) (int, map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	result := map[string]any{}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode %s response %d: %s", target, response.Code, response.Body.String())
	}
	return response.Code, result
}
