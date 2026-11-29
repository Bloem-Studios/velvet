package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// An administrator lists a performer's splits and undoes one; a user can do neither, and an undone
// split is not found again (unsplit was reachable only from tests).
func TestPerformerSplitRoutes(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	performer, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Corinne", Aliases: []storage.CreateCatalogEntityAliasParams{
			{Namespace: "stashdb", ExternalID: "s-1"}, {Namespace: "stashdb", ExternalID: "s-2"}}})
	if err != nil {
		t.Fatal(err)
	}
	split, err := database.SplitPerformer(ctx, performer.ID)
	if err != nil || len(split.EventIDs) != 1 {
		t.Fatalf("split %+v %v", split, err)
	}
	routes := func(role string) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "split-" + role + "-subject", Roles: []string{role}}},
			Audit: database, Entities: database, Scenes: database,
		}).Routes()
	}
	serve := func(routes http.Handler, method, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, nil)
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)
		return recorder
	}
	base := "/api/v1/libraries/" + library.ID + "/entities/" + performer.ID + "/splits"
	admin, user := routes("admin"), routes("user")
	if response := serve(user, http.MethodGet, base); response.Code != http.StatusForbidden {
		t.Fatalf("a user listed splits: %d", response.Code)
	}
	var listed struct {
		Items []map[string]any `json:"items"`
	}
	response := serve(admin, http.MethodGet, base)
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || response.Code != http.StatusOK ||
		len(listed.Items) != 1 || listed.Items[0]["id"] != split.EventIDs[0] || listed.Items[0]["newEntityId"] != split.NewEntities[0] {
		t.Fatalf("splits %d %s", response.Code, response.Body.String())
	}
	unsplit := base + "/" + split.EventIDs[0] + "/unsplit"
	if response := serve(user, http.MethodPost, unsplit); response.Code != http.StatusForbidden {
		t.Fatalf("a user undid a split: %d", response.Code)
	}
	if response := serve(admin, http.MethodPost, unsplit); response.Code != http.StatusOK {
		t.Fatalf("unsplit %d %s", response.Code, response.Body.String())
	}
	if response := serve(admin, http.MethodPost, unsplit); response.Code != http.StatusNotFound {
		t.Fatalf("an undone split was undone again: %d", response.Code)
	}
	response = serve(admin, http.MethodGet, base)
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || len(listed.Items) != 1 || listed.Items[0]["reversedAt"] == nil {
		t.Fatalf("splits after the unsplit %s", response.Body.String())
	}
}

// An unsplit after the split-off performer was merged into another is refused with a 409 that
// names that performer (it failed with invalid catalog relationship); unmerged,
// the split is undone.
func TestAnUnsplitAfterALaterMergeNamesThePerformer(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	performer, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Corinne", Aliases: []storage.CreateCatalogEntityAliasParams{
			{Namespace: "stashdb", ExternalID: "s-1"}, {Namespace: "stashdb", ExternalID: "s-2"}}})
	if err != nil {
		t.Fatal(err)
	}
	split, err := database.SplitPerformer(ctx, performer.ID)
	if err != nil || len(split.EventIDs) != 1 {
		t.Fatalf("split %+v %v", split, err)
	}
	other, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Corinne Elsewhere", Aliases: []storage.CreateCatalogEntityAliasParams{
			{Namespace: "theporndb", ExternalID: "t-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.MergeCatalogEntities(ctx, other.ID, split.NewEntities[0], "operator"); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "split-admin-subject", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database,
	}).Routes()
	unsplit := "/api/v1/libraries/" + library.ID + "/entities/" + performer.ID + "/splits/" + split.EventIDs[0] + "/unsplit"
	post := func() *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, unsplit, nil))
		return recorder
	}
	response := post()
	var refused struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &refused); err != nil || response.Code != http.StatusConflict ||
		refused.Error.Code != "performer_split_participant_merged" || refused.Error.Details["mergedIntoId"] != other.ID ||
		refused.Error.Details["mergedIntoName"] != "Corinne Elsewhere" {
		t.Fatalf("unsplit after a merge: %d %s", response.Code, response.Body.String())
	}
	if _, err := database.UnmergeCatalogEntity(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if response := post(); response.Code != http.StatusOK {
		t.Fatalf("unsplit after the unmerge: %d %s", response.Code, response.Body.String())
	}
}

// "Join again" after the keeper was merged into another performer answers the 409 that names that
// performer, asked from the split-off performer's page, and the survivor's page lists the split
// (the keeper had to exist, so both answered 404 or nothing).
func TestJoinAgainAfterTheKeeperWasMergedAwayNamesTheSurvivor(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	keeper, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Corinne", Aliases: []storage.CreateCatalogEntityAliasParams{
			{Namespace: "stashdb", ExternalID: "s-1"}, {Namespace: "stashdb", ExternalID: "s-2"}}})
	if err != nil {
		t.Fatal(err)
	}
	split, err := database.SplitPerformer(ctx, keeper.ID)
	if err != nil || len(split.NewEntities) != 1 {
		t.Fatalf("split %+v %v", split, err)
	}
	survivor, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Corinne Kept", Aliases: []storage.CreateCatalogEntityAliasParams{
			{Namespace: "theporndb", ExternalID: "t-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.MergeCatalogEntities(ctx, survivor.ID, keeper.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "split-admin-subject", Roles: []string{"admin"}}},
		Audit: database, Entities: database, Scenes: database,
	}).Routes()
	serve := func(method, path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
		return recorder
	}
	base := "/api/v1/libraries/" + library.ID + "/entities/"
	var listed struct {
		Items []map[string]any `json:"items"`
	}
	response := serve(http.MethodGet, base+survivor.ID+"/splits")
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || response.Code != http.StatusOK || len(listed.Items) != 1 {
		t.Fatalf("the survivor's splits: %d %s", response.Code, response.Body.String())
	}
	response = serve(http.MethodPost, base+split.NewEntities[0]+"/splits/"+split.EventIDs[0]+"/unsplit")
	var refused struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &refused); err != nil || response.Code != http.StatusConflict ||
		refused.Error.Code != "performer_split_participant_merged" || refused.Error.Details["mergedIntoId"] != survivor.ID {
		t.Fatalf("join again from the split-off page: %d %s", response.Code, response.Body.String())
	}
	if _, err := database.UnmergeCatalogEntity(ctx, survivor.ID); err != nil {
		t.Fatal(err)
	}
	if response := serve(http.MethodPost, base+split.NewEntities[0]+"/splits/"+split.EventIDs[0]+"/unsplit"); response.Code != http.StatusOK {
		t.Fatalf("join again after the unmerge: %d %s", response.Code, response.Body.String())
	}
}
