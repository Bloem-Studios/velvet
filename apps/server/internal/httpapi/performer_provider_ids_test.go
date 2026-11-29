package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Merging two performers that hold different StashDB IDs, or creating one with two, is refused with
// a clear message naming the IDs, and both performers stay; two ThePornDB IDs are allowed.
func TestMergingTwoPeoplesStashDBIDsIsRefused(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	create := func(name, externalID string) string {
		created, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: name,
			Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: "stashdb", ExternalID: externalID}}})
		if err != nil {
			t.Fatal(err)
		}
		return created.ID
	}
	destination, source := create("Ava Example", "s-1"), create("Ava Example", "s-2")
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-admin-subject-5b1c", Roles: []string{"admin"},
		}},
		Audit: database, Entities: database, Scenes: database,
	}).Routes()
	// A dry run answers the refusal before anything happens, and the merge itself the same.
	for _, dryRun := range []bool{true, false} {
		body := `{"sourceId":"` + source + `","reason":"operator merge","dryRun":` + fmt.Sprint(dryRun) + `}`
		request := httptest.NewRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities/"+destination+"/merge",
			strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)
		var answer struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Details struct {
					StashDBPeople []struct{ ExternalID, Name string } `json:"stashdbPeople"`
				} `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
			t.Fatalf("decode %q: %v", recorder.Body.String(), err)
		}
		if recorder.Code != http.StatusConflict || answer.Error.Code != "performer_stashdb_identity_conflict" ||
			!strings.Contains(answer.Error.Message, "StashDB lists these as different performers: Ava Example (s-1) and Ava Example (s-2)") ||
			len(answer.Error.Details.StashDBPeople) != 2 {
			t.Fatalf("dry run %v: status %d, body %s", dryRun, recorder.Code, recorder.Body.String())
		}
	}
	for _, id := range []string{destination, source} {
		if _, err := database.GetCatalogEntityGraph(ctx, id); err != nil {
			t.Fatalf("performer %s after a refused merge: %v", id, err)
		}
	}

	// Creating a performer with two StashDB IDs is refused too; with two ThePornDB IDs it is not.
	for _, item := range []struct {
		namespace string
		status    int
	}{{"stashdb", http.StatusConflict}, {"theporndb", http.StatusCreated}} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities", strings.NewReader(
			`{"kind":"performer","name":"Two IDs","externalAliases":[{"namespace":"`+item.namespace+`","externalId":"x-3"},{"namespace":"`+
				item.namespace+`","externalId":"x-4"}]}`))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)
		if recorder.Code != item.status {
			t.Fatalf("create with two %s IDs: status %d, body %s", item.namespace, recorder.Code, recorder.Body.String())
		}
	}
}
