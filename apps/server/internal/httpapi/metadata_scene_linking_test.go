package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Scene-data linking items over HTTP: the list's kind filter and
// the replace, keep and tie decisions.
func TestMatchReviewSceneLinkingItems(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stashdb.org/graphql", AllowedFields: []string{"external_alias", "studio", "performers"},
	})
	if err != nil {
		t.Fatal(err)
	}
	create := func(kind storage.CatalogEntityKind, name string) storage.CatalogEntity {
		entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID, Kind: kind, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return entity
	}
	manual := create(storage.CatalogEntityStudio, "Operator Studio")
	twins := []storage.CatalogEntity{create(storage.CatalogEntityPerformer, "Twin"), create(storage.CatalogEntityPerformer, "Twin")}
	if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityStudio, []string{manual.ID}); err != nil {
		t.Fatal(err)
	}
	observed := time.Now().UTC()
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, []storage.ProviderMetadataClaim{
		{Field: "studio", ValueJSON: json.RawMessage(`{"id":"remote-studio","name":"Provider Studio"}`),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: observed},
		{Field: "performers", ValueJSON: json.RawMessage(`[{"performer":{"id":"remote-twin","name":"Twin"}}]`),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: observed},
	}); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit: database, Metadata: database, Entities: database,
		MatchReview: metadataservice.NewMatchReview(database, metadataservice.New(database, metadataservice.Config{})),
	}).Routes()
	path := "/api/v1/libraries/" + library.ID + "/metadata/providers/" + provider.ID + "/matches"

	// A 0.3.0 client's list shows search candidates only.
	response := serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+scene.ID, nil)
	if items := decodeMatchReview(t, response)["items"].([]any); response.Code != http.StatusOK || len(items) != 0 {
		t.Fatalf("default list = %d %#v", response.Code, items)
	}
	requireMatchReviewError(t, serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+scene.ID+"&kind=studio_tie", nil),
		http.StatusBadRequest, "invalid_metadata_request")
	response = serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+scene.ID+"&kind=linking", nil)
	items := decodeMatchReview(t, response)["items"].([]any)
	if response.Code != http.StatusOK || len(items) != 2 {
		t.Fatalf("linking list = %d %#v", response.Code, items)
	}
	byKind := map[string]map[string]any{}
	for _, raw := range items {
		item := raw.(map[string]any)
		requireMatchCandidateKeys(t, item, "localEntities")
		byKind[item["kind"].(string)] = item
	}
	conflict, tie := byKind["studio_conflict"], byKind["performer_tie"]
	if conflict == nil || conflict["externalId"] != "remote-studio" || conflict["displayName"] != "Provider Studio" ||
		conflict["entityKind"] != "scene" || conflict["status"] != "pending" {
		t.Fatalf("conflict = %#v", conflict)
	}
	// An administrator also sees where the scene's studio came from.
	requireCanonicalJSON(t, "conflict local entities", conflict["localEntities"],
		`[{"id":"`+manual.ID+`","kind":"studio","name":"Operator Studio","sceneCount":1,`+
			`"linkSource":{"kind":"manual","noLongerReturned":false}}]`)
	if tie == nil || tie["externalId"] != "remote-twin" || len(tie["localEntities"].([]any)) != 2 {
		t.Fatalf("tie = %#v", tie)
	}

	review := func(item map[string]any, body map[string]any) *httptestResponse {
		t.Helper()
		return serveMatchReview(t, routes, http.MethodPost, path+"/"+item["id"].(string)+"/review", body)
	}
	// A conflict takes replace or keep; a tie takes matched with one of its
	// local entities.
	for _, wrong := range []struct {
		item map[string]any
		body map[string]any
	}{
		{conflict, map[string]any{"decision": "matched"}},
		{conflict, map[string]any{"decision": "replace", "entityId": manual.ID}},
		{tie, map[string]any{"decision": "replace"}},
		{tie, map[string]any{"decision": "matched"}},
		{tie, map[string]any{"decision": "matched", "entityId": manual.ID}},
	} {
		requireMatchReviewError(t, review(wrong.item, wrong.body), http.StatusBadRequest, "invalid_metadata_request")
	}
	response = review(tie, map[string]any{"decision": "matched", "entityId": twins[1].ID})
	decided := decodeMatchReview(t, response)
	if response.Code != http.StatusOK || decided["status"] != "matched" || decided["matchedEntityId"] != twins[1].ID ||
		decided["kind"] != "performer_tie" || decided["reviewedBy"] != "metadata-admin" {
		t.Fatalf("tie decision = %d %#v", response.Code, decided)
	}
	response = review(conflict, map[string]any{"decision": "keep"})
	decided = decodeMatchReview(t, response)
	if response.Code != http.StatusOK || decided["status"] != "keep_separate" || decided["kind"] != "studio_conflict" {
		t.Fatalf("keep decision = %d %#v", response.Code, decided)
	}
	performers, err := database.ListSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer)
	if err != nil || len(performers) != 1 || performers[0].ID != twins[1].ID {
		t.Fatalf("tie decision linked %#v %v", performers, err)
	}
	studios, err := database.ListSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityStudio)
	if err != nil || len(studios) != 1 || studios[0].ID != manual.ID {
		t.Fatalf("keep changed the studio: %#v %v", studios, err)
	}

	// Replacing with a studio whose name two local studios share is refused.
	create(storage.CatalogEntityStudio, "Shared Name")
	create(storage.CatalogEntityStudio, "Shared Name")
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, []storage.ProviderMetadataClaim{
		{Field: "studio", ValueJSON: json.RawMessage(`{"id":"shared-studio","name":"Shared Name"}`),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: observed},
	}); err != nil {
		t.Fatal(err)
	}
	response = serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+scene.ID+"&kind=linking&status=pending", nil)
	pending := decodeMatchReview(t, response)["items"].([]any)
	if len(pending) != 1 {
		t.Fatalf("pending = %#v", pending)
	}
	requireMatchReviewError(t, review(pending[0].(map[string]any), map[string]any{"decision": "replace"}),
		http.StatusConflict, "metadata_match_ambiguous")
}

type httptestResponse = httptest.ResponseRecorder
