package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Saved searches are user data: Core forwards each one as a typed
// home-rails.v7 operation and stores nothing.
func TestSavedSearchesForwardTypedOperations(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	alice := extensions.ActorSubject(true, "https://issuer.example", "alice")
	before := time.Now().UTC()
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	filters := `{"contentCategory":"gay","sort":"date","tags":"tag-1,tag-2","vrFilter":"vr-only"}`
	stored := &userdata.SavedSearch{ID: "search-1", Name: "Girls VR, newest", Page: "scenes", Query: "beach",
		Filters: json.RawMessage(filters), CreatedAt: at, UpdatedAt: at}

	provider.result = userdata.Result{SavedSearch: stored}
	saved := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/saved-searches/search-1"),
		map[string]any{"name": "Girls VR, newest", "page": "scenes", "query": "beach", "filters": json.RawMessage(filters)},
		http.StatusOK)
	sent := provider.request
	if sent.Operation != userdata.OpPutSavedSearch || sent.SavedSearchID != "search-1" || sent.SavedSearch == nil ||
		sent.SavedSearch.Name != "Girls VR, newest" || sent.SavedSearch.Page != "scenes" || sent.SavedSearch.Query != "beach" ||
		string(sent.SavedSearch.Filters) != filters || sent.ClearGeneration == nil || *sent.ClearGeneration != 0 ||
		sent.At.Before(before) || provider.subject != alice || provider.role != "user" {
		t.Fatalf("put_saved_search was forwarded wrongly: %#v", provider)
	}
	if saved["id"] != "search-1" || saved["page"] != "scenes" || saved["createdAt"] != at.Format(time.RFC3339) ||
		saved["filters"].(map[string]any)["vrFilter"] != "vr-only" || len(saved) != 7 {
		t.Fatalf("the stored saved search was not answered: %#v", saved)
	}

	// No query and no filters: forwarded as absent, the plugin stores "" and {}.
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/saved-searches/search-2"),
		map[string]any{"name": "All performers", "page": "performers", "filters": nil}, http.StatusOK)
	if input := provider.request.SavedSearch; input.Query != "" || input.Filters != nil {
		t.Fatalf("absent query and filters: %#v", input)
	}

	provider.result = userdata.Result{SavedSearches: []userdata.SavedSearch{*stored}}
	listed := performJSONRequest(t, routes, http.MethodGet, "/api/v1/saved-searches", nil, http.StatusOK)
	if provider.request.Operation != userdata.OpListSavedSearches || len(listed["items"].([]any)) != 1 {
		t.Fatalf("saved searches were not listed: %#v", listed)
	}
	provider.result = userdata.Result{}
	empty := performJSONRequest(t, routes, http.MethodGet, "/api/v1/saved-searches", nil, http.StatusOK)
	if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("an empty list must be [], not null: %#v", empty)
	}

	performJSONRequest(t, routes, http.MethodDelete, withGeneration("/api/v1/saved-searches/search-1"), nil, http.StatusNoContent)
	if provider.request.Operation != userdata.OpDeleteSavedSearch || provider.request.SavedSearchID != "search-1" ||
		provider.request.ClearGeneration == nil {
		t.Fatalf("delete_saved_search was forwarded wrongly: %#v", provider.request)
	}
}

// A saved-search write is a checked write: without its generation it is
// refused before the plugin, and so is one made for another account.
func TestSavedSearchWritesNeedTheirGenerationAndAccount(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	body := map[string]any{"name": "n", "page": "scenes"}
	for _, operation := range []struct{ method, path string }{
		{http.MethodPut, "/api/v1/saved-searches/search-1"},
		{http.MethodDelete, "/api/v1/saved-searches/search-1"},
	} {
		performJSONRequest(t, routes, operation.method, operation.path, body, http.StatusPreconditionRequired)
		performJSONRequest(t, routes, operation.method,
			withGeneration(operation.path)+"&expectedAccount="+accountOf("oidc\x00https://issuer.example\x00bob"),
			body, http.StatusConflict)
	}
	if provider.request.Operation != "" {
		t.Fatalf("a refused write reached the plugin: %#v", provider.request)
	}
}

func TestSavedSearchesUnavailableAndUpgrade(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	operations := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/saved-searches", nil},
		{http.MethodPut, withGeneration("/api/v1/saved-searches/search-1"), map[string]any{"name": "n", "page": "scenes"}},
		{http.MethodDelete, withGeneration("/api/v1/saved-searches/search-1"), nil},
	}
	withoutProvider := accountCollectionsHandler(t, database, nil, alicePrincipal, true)
	outdated := accountCollectionsHandler(t, database, &userDataForwarder{err: userdata.ErrUpgradeRequired}, alicePrincipal, true)
	device := accountCollectionsHandler(t, database, &userDataForwarder{}, httpapi.Principal{Kind: httpapi.PrincipalDeviceToken,
		Subject: "device-1", Scopes: []string{"catalog:read"}}, true)
	for _, operation := range operations {
		if body := performJSONRequest(t, withoutProvider, operation.method, operation.path, operation.body,
			http.StatusServiceUnavailable); apiErrorCode(body) != "user_data_unavailable" {
			t.Fatalf("%s %s without a provider: %#v", operation.method, operation.path, body)
		}
		if body := performJSONRequest(t, outdated, operation.method, operation.path, operation.body,
			http.StatusServiceUnavailable); apiErrorCode(body) != "user_data_upgrade_required" {
			t.Fatalf("%s %s with a provider older than home-rails.v7: %#v", operation.method, operation.path, body)
		}
		performJSONRequest(t, device, operation.method, operation.path, operation.body, http.StatusForbidden)
		request := httptest.NewRequest(operation.method, operation.path, strings.NewReader("{}"))
		request.Header.Set("Velvet-API-Version", "v2")
		response := httptest.NewRecorder()
		withoutProvider.ServeHTTP(response, request)
		if response.Code != http.StatusUpgradeRequired {
			t.Fatalf("%s %s must negotiate the API version, got %d", operation.method, operation.path, response.Code)
		}
	}
}

// A status read reports the categories the provider serves: a home-rails.v6
// provider's 10, never a saved_searches it did not issue, and a v7 provider's
// 11, in the body and the header alike.
func TestUserDataStatusNamesOnlyTheCategoriesTheProviderServes(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	for _, contract := range []string{userdata.ContractV6, userdata.ContractV7} {
		generations := userdata.ClearGenerations{}
		for _, category := range userdata.CategoriesFor(contract) {
			generations[category] = 0
		}
		provider := &userDataForwarder{result: userdata.Result{ClearGenerations: generations}}
		routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
		request := httptest.NewRequest(http.MethodGet, "/api/v1/user-data", nil)
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		var body struct {
			ClearGenerations map[string]int64 `json:"clearGenerations"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil {
			t.Fatalf("%s status: %d %s", contract, response.Code, response.Body.String())
		}
		_, named := body.ClearGenerations[userdata.CategorySavedSearches]
		inHeader := strings.Contains(response.Header().Get(userdata.ClearGenerationsHeader), userdata.CategorySavedSearches)
		want := contract == userdata.ContractV7
		if len(body.ClearGenerations) != len(generations) || named != want || inHeader != want {
			t.Fatalf("%s status names %v (header %q)", contract, body.ClearGenerations,
				response.Header().Get(userdata.ClearGenerationsHeader))
		}
	}
}
