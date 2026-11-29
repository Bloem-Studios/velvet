package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// An administrator lists the possible same performers, counts them, and decides one; a merge of
// StashDB's two performers is refused; a user can do none of it.
func TestPerformerProposalRoutes(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	ids := []string{}
	for _, externalID := range []string{"s-1", "s-2"} {
		created, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityPerformer, Name: "Bea Example",
			Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: "stashdb", ExternalID: externalID}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, created.ID)
	}
	if _, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: library.ID,
		Key: "stashdb", Name: "StashDB", Version: "1", AllowedFields: []string{"name", "external_alias"},
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
		Endpoint: "https://box.example:8443/nested/graphql?route=public"}); err != nil {
		t.Fatal(err)
	}
	if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer, ids); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ReconcilePerformerIdentity(ctx, ids[1], true); err != nil {
		t.Fatal(err)
	}
	routes := func(role string) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "proposals-" + role + "-subject", Roles: []string{role}}},
			Audit: database, Entities: database, Scenes: database, Metadata: database,
		}).Routes()
	}
	serve := func(routes http.Handler, method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)
		return recorder
	}
	base := "/api/v1/libraries/" + library.ID + "/performer-proposals"
	admin, user := routes("admin"), routes("user")
	if response := serve(user, http.MethodGet, base, ""); response.Code != http.StatusForbidden {
		t.Fatalf("a user listed proposals: %d", response.Code)
	}
	var page struct {
		Items []struct {
			ID, Kind, Reason string
			Mergeable        bool
			StashDBPeople    []struct{ ExternalID, URL string } `json:"stashdbPeople"`
			Performers       []struct {
				Name        string
				ProviderIDs []struct{ Namespace, ExternalID, URL string } `json:"providerIds"`
				Profile     *struct {
					AKACount int `json:"akaCount"`
					Links    []string
					Studios  []string
				}
				ProviderProfiles []struct{ Namespace, ExternalID string } `json:"providerProfiles"`
			}
			Scenes []struct {
				ID, Title string
				Credits   []struct{ Provider, ExternalID string }
			}
		}
		Total int
	}
	response := serve(admin, http.MethodGet, base+"?reason=stashdb_people_differ", "")
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != http.StatusOK || page.Total != 1 ||
		page.Items[0].Mergeable || len(page.Items[0].StashDBPeople) != 2 || len(page.Items[0].Performers) != 2 ||
		len(page.Items[0].Performers[0].ProviderIDs) != 1 {
		t.Fatalf("list %d %s", response.Code, response.Body.String())
	}
	checkPageURL := func(id, pageURL string) {
		t.Helper()
		if want := "https://box.example:8443/nested/performers/" + id; pageURL != want {
			t.Fatalf("performer page = %q, want %q", pageURL, want)
		}
	}
	for _, person := range page.Items[0].StashDBPeople {
		checkPageURL(person.ExternalID, person.URL)
	}
	for _, performer := range page.Items[0].Performers {
		for _, id := range performer.ProviderIDs {
			checkPageURL(id.ExternalID, id.URL)
		}
		// What the review queue compares: always a profile, even an empty one.
		if performer.Profile == nil || performer.Profile.Links == nil || performer.Profile.Studios == nil ||
			performer.ProviderProfiles == nil {
			t.Fatalf("performer without its profile: %s", response.Body.String())
		}
	}
	// The pair's evidence is the scene both are on.
	if scenes := page.Items[0].Scenes; len(scenes) != 1 || scenes[0].ID != scene.ID || scenes[0].Credits == nil {
		t.Fatalf("scenes %s", response.Body.String())
	}
	if response := serve(admin, http.MethodGet, base+"/count", ""); !strings.Contains(response.Body.String(), `"pending":1`) {
		t.Fatalf("count %d %s", response.Code, response.Body.String())
	}
	// "Seen" is for a stays card only: this pair is not one, so it has no fingerprint
	// and Seen is refused as out of date; a user cannot mark anything, and the body is checked.
	if strings.Contains(response.Body.String(), "staysFingerprint") {
		t.Fatalf("a pair that is not a stays card has a fingerprint: %s", response.Body.String())
	}
	seen := base + "/" + page.Items[0].ID + "/seen"
	fingerprint := `{"fingerprint":"` + strings.Repeat("a", 64) + `"}`
	for _, example := range []struct {
		routes     http.Handler
		path, body string
		code       int
		errorCode  string
	}{
		{user, seen, fingerprint, http.StatusForbidden, ""},
		{admin, seen, `{"fingerprint":"short"}`, http.StatusBadRequest, "invalid_request"},
		{admin, seen, `{"fingerprint":"` + strings.Repeat("a", 64) + `","decision":"merge"}`, http.StatusBadRequest, ""},
		{admin, base + "/missing/seen", fingerprint, http.StatusNotFound, "performer_proposal_not_found"},
		{admin, seen, fingerprint, http.StatusConflict, "metadata_match_stale"},
	} {
		response := serve(example.routes, http.MethodPost, example.path, example.body)
		if response.Code != example.code || !strings.Contains(response.Body.String(), example.errorCode) {
			t.Fatalf("seen %s %s: %d %s", example.path, example.body, response.Code, response.Body.String())
		}
	}
	if response := serve(admin, http.MethodGet, base+"/count", ""); !strings.Contains(response.Body.String(), `"pending":1`) {
		t.Fatalf("a refused Seen changed the count: %s", response.Body.String())
	}
	decision := base + "/" + page.Items[0].ID + "/decision"
	if response := serve(admin, http.MethodPost, decision, `{"decision":"merge"}`); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "performer_stashdb_identity_conflict") {
		t.Fatalf("merge %d %s", response.Code, response.Body.String())
	}
	// What the page showed is for move_id only, and must name something.
	for _, body := range []string{
		`{"decision":"not_same","expectedDestinationId":"other"}`,
		`{"decision":"move_id","expectedDestinationId":""}`,
		`{"decision":"move_id","expectedProviderIds":[{"namespace":"theporndb","externalId":""}]}`,
		`{"decision":"move_id","expectedProviderIds":[{"namespace":"theporndb"}]}`,
	} {
		if response := serve(admin, http.MethodPost, decision, body); response.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, response.Code, response.Body.String())
		}
	}
	if response := serve(user, http.MethodPost, decision, `{"decision":"not_same"}`); response.Code != http.StatusForbidden {
		t.Fatalf("a user decided: %d", response.Code)
	}
	if response := serve(admin, http.MethodPost, decision, `{"decision":"not_same"}`); response.Code != http.StatusNoContent {
		t.Fatalf("not the same %d %s", response.Code, response.Body.String())
	}
	if response := serve(admin, http.MethodGet, base+"/count", ""); !strings.Contains(response.Body.String(), `"pending":0`) {
		t.Fatalf("count after the decision %s", response.Body.String())
	}
	if response := serve(admin, http.MethodPost, decision, `{"decision":"reopen"}`); response.Code != http.StatusNoContent {
		t.Fatalf("reopen %d %s", response.Code, response.Body.String())
	}
}

func TestPerformerProposalMergeRefusesNewStashDBNamesakeAmbiguity(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	ids := []string{}
	for _, identity := range []struct{ namespace, externalID string }{
		{"theporndb", "moving"}, {"stashdb", "right"}, {"stashdb", "other"},
	} {
		performer, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Corinne",
			Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: identity.namespace, ExternalID: identity.externalID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, performer.ID)
	}
	if _, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: library.ID,
		Key: "stashdb", Name: "StashDB", Version: "1", AllowedFields: []string{"name", "external_alias"},
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
		Endpoint: "https://box.example:8443/nested/graphql?route=public"}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ReconcilePerformerIdentity(ctx, ids[0], true); err != nil {
		t.Fatal(err)
	}
	page, err := database.ListPerformerIdentityProposals(ctx, storage.PerformerProposalParams{LibraryID: library.ID, Limit: 10})
	if err != nil || len(page.Items) != 2 || !page.Items[0].Mergeable || !page.Items[1].Mergeable {
		t.Fatalf("expected two previously mergeable proposals: %+v, %v", page, err)
	}
	if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer, ids); err != nil {
		t.Fatal(err)
	}

	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "proposal-reviewer", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database, Metadata: database,
	}).Routes()
	base := "/api/v1/libraries/" + library.ID + "/performer-proposals"
	for _, item := range page.Items {
		result := performJSONRequest(t, admin, http.MethodPost, base+"/"+item.ID+"/decision",
			map[string]string{"decision": "merge"}, http.StatusConflict)
		apiError, _ := result["error"].(map[string]any)
		if apiError["code"] != "ambiguous_stashdb_performer" {
			t.Fatalf("merge conflict = %+v", result)
		}
	}
	linked, err := database.ListSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer)
	if err != nil || len(linked) != 3 {
		t.Fatalf("scene credits after refused merges = %+v, %v", linked, err)
	}
}
