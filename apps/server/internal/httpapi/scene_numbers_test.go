package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

// A scene read carries the scene's stable number, which maps back to the scene.
func TestSceneReadCarriesAStableNumberThatResolvesBack(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Scenes:  database,
		Catalog: catalogread.New(database),
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalUserDevice,
			Subject: "viewer", Roles: []string{"user"}, CredentialID: "quest"}},
	})
	routes := handler.Routes()
	first := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	again := performJSONRequest(t, routes, http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	number, ok := first["numericId"].(float64)
	if !ok || number < 1 || again["numericId"] != first["numericId"] {
		t.Fatalf("scene numbers = %v, %v", first["numericId"], again["numericId"])
	}
	resolved := performJSONRequest(t, routes, http.MethodGet, fmt.Sprintf("/api/v1/scene-numbers/%d", int64(number)),
		nil, http.StatusOK)
	if resolved["sceneId"] != scene.ID || resolved["numericId"] != number {
		t.Fatalf("scene number resolved to %v", resolved)
	}
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/scene-numbers/987654", nil, http.StatusNotFound)
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/scene-numbers/zero", nil, http.StatusBadRequest)
}
