package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Both public entity claim lists carry each claim's status and, for an
// expired claim, when it expired; every other claim carries expiredAt null.
func TestEntityClaimListsCarryExpiryStatus(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Claim status performer"})
	if err != nil {
		t.Fatal(err)
	}
	accepted := time.Now().UTC()
	tmdb, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "tmdb-status", Name: "TMDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTMDBPluginID,
		ContentProfile: storage.MetadataContentProfileGeneral, TermsAcceptedAt: &accepted,
		AllowedFields: []string{"external_alias", "name"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, claim := range []struct {
		value    string
		observed time.Time
	}{
		{`"Expired TMDB"`, time.Date(2020, 1, 15, 9, 30, 0, 0, time.UTC)},
		{`"Fresh TMDB"`, time.Now().UTC().Add(-time.Hour)},
	} {
		if _, err := database.AccumulateMetadataClaims(ctx, tmdb.ID, entity.ID, []storage.ProviderMetadataClaim{{
			Field: "name", ValueJSON: json.RawMessage(claim.value), EvidenceJSON: json.RawMessage(`{}`),
			Confidence: 1, Authority: 50, ObservedAt: claim.observed}}); err != nil {
			t.Fatal(err)
		}
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "claim-status-admin", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database, Metadata: database, Catalog: catalogread.New(database),
	}).Routes()

	expect := func(label string, claims []any) {
		t.Helper()
		byValue := map[string]map[string]any{}
		for _, item := range claims {
			claim := item.(map[string]any)
			if _, ok := claim["expiredAt"]; !ok {
				t.Fatalf("%s: expiredAt must always be present: %#v", label, claim)
			}
			byValue[claim["value"].(string)] = claim
		}
		if expired := byValue["Expired TMDB"]; expired["status"] != "expired" || expired["expiredAt"] != "2020-07-15T09:30:01Z" {
			t.Fatalf("%s: expired claim: %#v", label, expired)
		}
		if fresh := byValue["Fresh TMDB"]; fresh["status"] != "eligible" || fresh["expiredAt"] != nil {
			t.Fatalf("%s: fresh claim: %#v", label, fresh)
		}
	}
	comparison := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities/"+entity.ID+"/metadata?field=name", nil, http.StatusOK)
	expect("comparison", comparison["claims"].([]any))
	if resolution := comparison["resolution"].(map[string]any); resolution["value"] != "Fresh TMDB" ||
		resolution["candidateCount"] != float64(1) {
		t.Fatalf("the expired claim must not resolve: %#v", resolution)
	}
	graph := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities/"+entity.ID, nil, http.StatusOK)
	expect("entity graph", graph["metadataClaims"].([]any))
}
