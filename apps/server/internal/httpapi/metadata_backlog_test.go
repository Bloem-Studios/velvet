package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Administrators read each provider's lookup backlog, its hold and whether
// lookups are paused; other accounts cannot.
func TestMetadataProviderBacklogIsAnAdministratorRead(t *testing.T) {
	ctx := context.Background()
	database, library, _ := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "timestamp.trade", Name: "Timestamp Trade", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTimestampTradePluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://timestamp.trade",
		AllowedFields: []string{"marker_set"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.DeferMetadataProviderRefresh(ctx, storage.MetadataProviderRefreshTarget{ProviderID: provider.ID,
		LibraryID: library.ID, EntityID: "scene", Purpose: "recurring", DueAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExtendMetadataProviderHold(ctx, provider.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/libraries/" + library.ID + "/metadata/provider-backlog"
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "backlog-admin", Roles: []string{"admin"}}}, Audit: database, Metadata: database})
	body := performJSONRequest(t, admin.Routes(), http.MethodGet, path, nil, http.StatusOK)
	items, _ := body["items"].([]any)
	if body["metadataLookupsPaused"] != false || len(items) != 1 {
		t.Fatalf("backlog = %#v", body)
	}
	item := items[0].(map[string]any)
	hold, _ := item["hold"].(map[string]any)
	if item["providerId"] != provider.ID || item["targets"] != float64(1) || item["overdue"] != float64(1) ||
		item["oldestDueAt"] == nil || hold["active"] != true || hold["until"] == nil {
		t.Fatalf("backlog item = %#v", item)
	}
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}, Audit: database, Metadata: database})
	performJSONRequest(t, user.Routes(), http.MethodGet, path, nil, http.StatusForbidden)
}
