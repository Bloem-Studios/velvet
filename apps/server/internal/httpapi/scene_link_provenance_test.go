package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// Link provenance over HTTP: only administrators see where a
// scene's links came from, and an entity_merge item is decided with merge.
func TestSceneLinkProvenanceIsAdministratorOnly(t *testing.T) {
	ctx := context.Background()
	database, dsn := storagetest.OpenDSN(t)
	library, scene := seedHTTPCatalogFixture(t, database)
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stashdb.org/graphql", AllowedFields: []string{"external_alias", "performers"},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(value string) storage.ProviderMetadataClaim {
		return storage.ProviderMetadataClaim{Field: "performers", ValueJSON: json.RawMessage(value),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: time.Now().UTC()}
	}
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, []storage.ProviderMetadataClaim{
		claim(`[{"performer":{"id":"p-1","name":"Provider Performer"}},{"performer":{"id":"p-2","name":"Gone"}}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, []storage.ProviderMetadataClaim{
		claim(`[{"performer":{"id":"p-1","name":"Provider Performer"}}]`),
	}); err != nil {
		t.Fatal(err)
	}
	performer, err := database.ResolveCatalogEntityAlias(ctx, library.ID, "stashdb", "p-1")
	if err != nil {
		t.Fatal(err)
	}
	gone, err := database.ResolveCatalogEntityAlias(ctx, library.ID, "stashdb", "p-2")
	if err != nil {
		t.Fatal(err)
	}
	other, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "theporndb", Name: "ThePornDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://theporndb.net/graphql", AllowedFields: []string{"external_alias", "performers"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AccumulateSceneMetadataClaims(ctx, other.ID, scene.ID, []storage.ProviderMetadataClaim{
		claim(`[{"performer":{"id":"other-1","name":"Provider Performer"}}]`),
	}); err != nil {
		t.Fatal(err)
	}
	imported, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Imported Performer",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(ctx, `INSERT INTO scene_entity_relationships (scene_id,entity_id,position)
		VALUES ($1,$2,2)`, scene.ID, imported.ID); err != nil {
		t.Fatal(err)
	}
	list := func(principal httpapi.Principal, query string) []map[string]any {
		t.Helper()
		routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: principal},
			Audit: database, Entities: database}).Routes()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/"+scene.ID+"/relationships/performer"+query, nil)
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("list = %d %s", response.Code, response.Body.String())
		}
		var decoded struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil || len(decoded.Items) != 3 {
			t.Fatalf("list body = %s %v", response.Body.String(), err)
		}
		return decoded.Items
	}
	admin := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}
	sources := map[string]any{}
	for _, item := range list(admin, "") {
		sources[item["id"].(string)] = item["linkSource"]
	}
	requireCanonicalJSON(t, "returned link source", sources[performer], `{"kind":"provider","providerId":"`+
		provider.ID+`","providerKey":"stashdb","providerName":"StashDB","noLongerReturned":false}`)
	requireCanonicalJSON(t, "no longer returned link source", sources[gone], `{"kind":"provider","providerId":"`+
		provider.ID+`","providerKey":"stashdb","providerName":"StashDB","noLongerReturned":true}`)
	if sources[imported.ID] != nil {
		t.Fatalf("legacy caller received provenance for an imported link: %#v", sources[imported.ID])
	}
	for _, item := range list(admin, "?linkSourceVersion=2") {
		sources[item["id"].(string)] = item["linkSource"]
	}
	requireCanonicalJSON(t, "imported link source", sources[imported.ID], `{"kind":"imported","noLongerReturned":false}`)
	requireCanonicalJSON(t, "ranked supporting providers", sources[performer], `{"kind":"provider","providerId":"`+
		provider.ID+`","providerKey":"stashdb","providerName":"StashDB","noLongerReturned":false,"providers":[`+
		`{"providerId":"`+provider.ID+`","providerKey":"stashdb","providerName":"StashDB"},`+
		`{"providerId":"`+other.ID+`","providerKey":"theporndb","providerName":"ThePornDB"}]}`)
	for _, principal := range []httpapi.Principal{
		{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}},
		{Kind: httpapi.PrincipalDeviceToken, Subject: "device", Scopes: []string{"catalog:read", "catalog:write"}},
	} {
		for _, item := range list(principal, "?linkSourceVersion=2") {
			if _, leaked := item["linkSource"]; leaked {
				t.Fatalf("%s received link provenance: %#v", principal.Subject, item)
			}
		}
	}
}

// A Match Review merge of two performers holding different StashDB IDs goes through when StashDB
// redirected one ID to the other, and is refused without that redirect: a performer holds one ID
// per provider.
func TestMatchReviewEntityMergeOverHTTP(t *testing.T) {
	ctx := context.Background()
	database, library, _ := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stashdb.org/graphql", AllowedFields: []string{"external_alias"},
	})
	if err != nil {
		t.Fatal(err)
	}
	entity := func(name, externalID string) storage.CatalogEntity {
		created, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityPerformer, Name: name,
			Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: "stashdb", ExternalID: externalID}}})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	collide := func(entity storage.CatalogEntity, externalID, evidence string) {
		t.Helper()
		if _, err := database.AccumulateMetadataClaims(ctx, provider.ID, entity.ID, []storage.ProviderMetadataClaim{{
			Field: "external_alias", ValueJSON: json.RawMessage(`{"namespace":"stashdb","externalId":"` + externalID + `"}`),
			EvidenceJSON: json.RawMessage(evidence), Confidence: 1, Authority: 50, ObservedAt: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
	}
	duplicate, survivor := entity("Old Name", "p-old"), entity("New Name", "p-new")
	collide(duplicate, "p-new", `{"externalId":"p-old","mergedIntoId":"p-new"}`)
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "metadata-admin", Roles: []string{"admin"}}},
		Audit: database, Metadata: database, Entities: database,
		MatchReview: metadataservice.NewMatchReview(database, metadataservice.New(database, metadataservice.Config{})),
	}).Routes()
	path := "/api/v1/libraries/" + library.ID + "/metadata/providers/" + provider.ID + "/matches"
	response := serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+duplicate.ID+"&kind=linking", nil)
	items := decodeMatchReview(t, response)["items"].([]any)
	if response.Code != http.StatusOK || len(items) != 1 {
		t.Fatalf("entity merge list = %d %#v", response.Code, items)
	}
	item := items[0].(map[string]any)
	requireMatchCandidateKeys(t, item, "localEntities", "matchedEntityId")
	if item["kind"] != "entity_merge" || item["externalId"] != "p-new" || item["matchedEntityId"] != survivor.ID ||
		item["entityKind"] != "performer" || item["displayName"] != "New Name" {
		t.Fatalf("entity merge item = %#v", item)
	}
	requireMatchReviewError(t, serveMatchReview(t, routes, http.MethodPost, path+"/"+item["id"].(string)+"/review",
		map[string]any{"decision": "matched"}), http.StatusBadRequest, "invalid_metadata_request")
	response = serveMatchReview(t, routes, http.MethodPost, path+"/"+item["id"].(string)+"/review",
		map[string]any{"decision": "merge"})
	decided := decodeMatchReview(t, response)
	if response.Code != http.StatusOK || decided["status"] != "matched" || decided["kind"] != "entity_merge" {
		t.Fatalf("merge decision = %d %#v", response.Code, decided)
	}
	if owner, err := database.ResolveCatalogEntityAlias(ctx, library.ID, "stashdb", "p-old"); err != nil ||
		owner != survivor.ID {
		t.Fatalf("the merge decision did not merge the entities: %q %v", owner, err)
	}

	// Without StashDB's redirect, the two IDs are two people: the merge decision is refused.
	other, held := entity("Other Name", "q-old"), entity("Held Name", "q-new")
	collide(other, "q-new", `{}`)
	response = serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+other.ID+"&kind=linking", nil)
	items = decodeMatchReview(t, response)["items"].([]any)
	if response.Code != http.StatusOK || len(items) != 1 {
		t.Fatalf("second entity merge list = %d %#v", response.Code, items)
	}
	requireMatchReviewError(t, serveMatchReview(t, routes, http.MethodPost, path+"/"+items[0].(map[string]any)["id"].(string)+"/review",
		map[string]any{"decision": "merge"}), http.StatusConflict, "performer_stashdb_identity_conflict")
	if owner, err := database.ResolveCatalogEntityAlias(ctx, library.ID, "stashdb", "q-old"); err != nil || owner != other.ID {
		t.Fatalf("a refused merge decision moved the ID: %q %v", owner, err)
	}
	_ = held
}

func TestCatalogMergeRoutesRefuseCompetingStashDBNamesakes(t *testing.T) {
	for _, route := range []string{"manual", "entity merge review"} {
		t.Run(route, func(t *testing.T) {
			ctx := context.Background()
			database, dsn := storagetest.OpenDSN(t)
			library, scene := seedHTTPCatalogFixture(t, database)
			create := func(namespace, id string) string {
				t.Helper()
				entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
					LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Corinne",
					Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: namespace, ExternalID: id}},
				})
				if err != nil {
					t.Fatal(err)
				}
				return entity.ID
			}
			source, right, other := create("theporndb", "moving"), create("stashdb", "right"), create("stashdb", "other")
			raw, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.ExecContext(ctx, `INSERT INTO scenes (id, library_id, title, created_at, updated_at)
				SELECT 'scene-b', library_id, 'Scene B', created_at, updated_at FROM scenes WHERE id = $1`, scene.ID); err != nil {
				t.Fatal(err)
			}
			if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer, []string{source, right}); err != nil {
				t.Fatal(err)
			}
			if err := database.SetSceneCatalogEntities(ctx, "scene-b", storage.CatalogEntityPerformer, []string{source, other}); err != nil {
				t.Fatal(err)
			}
			routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
					Subject: "metadata-admin", Roles: []string{"admin"}}},
				Audit: database, Metadata: database, Entities: database,
				MatchReview: metadataservice.NewMatchReview(database, metadataservice.New(database, metadataservice.Config{})),
			}).Routes()
			base := "/api/v1/libraries/" + library.ID
			if route == "manual" {
				for _, dryRun := range []bool{false, true} {
					response := serveMatchReview(t, routes, http.MethodPost, base+"/entities/"+right+"/merge",
						map[string]any{"sourceId": source, "reason": "operator merge", "dryRun": dryRun})
					requireMatchReviewError(t, response, http.StatusConflict, "ambiguous_stashdb_performer")
				}
			} else {
				provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
					LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
					AllowedFields: []string{"external_alias"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := database.AccumulateMetadataClaims(ctx, provider.ID, source, []storage.ProviderMetadataClaim{{
					Field: "external_alias", ValueJSON: json.RawMessage(`{"namespace":"stashdb","externalId":"right"}`),
					EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: time.Now().UTC(),
				}}); err != nil {
					t.Fatal(err)
				}
				path := base + "/metadata/providers/" + provider.ID + "/matches"
				response := serveMatchReview(t, routes, http.MethodGet, path+"?entityId="+source+"&kind=linking", nil)
				items, _ := decodeMatchReview(t, response)["items"].([]any)
				if response.Code != http.StatusOK || len(items) != 1 {
					t.Fatalf("entity merge list = %d %#v", response.Code, items)
				}
				item := items[0].(map[string]any)
				if item["kind"] != "entity_merge" || item["matchedEntityId"] != right {
					t.Fatalf("entity merge item = %#v", item)
				}
				response = serveMatchReview(t, routes, http.MethodPost, path+"/"+item["id"].(string)+"/review",
					map[string]any{"decision": "merge"})
				requireMatchReviewError(t, response, http.StatusConflict, "ambiguous_stashdb_performer")
			}
			linked, err := database.ListSceneCatalogEntities(ctx, "scene-b", storage.CatalogEntityPerformer)
			if err != nil || len(linked) != 2 || linked[0].ID != source || linked[1].ID != other {
				t.Fatalf("scene B credits after refused merge = %+v, %v", linked, err)
			}
		})
	}
}
