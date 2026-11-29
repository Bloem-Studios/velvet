package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// The same person lands in one bucket whichever way they open a scene: the
// accountId Core reports to their own token (GET /api/v1/client-policy,
// which the gateway asks for a browser session) is the bucket of their own
// Web open, and a gateway read naming it (DeoVR from the session, the WebXR
// Hub) is charged to that same bucket.
func TestOneUserOneBucketAcrossWebAndGateway(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	spy := &sceneOpenSpy{Service: service, calls: make(chan sceneOpenCall, 8)}
	handlerFor := func(principal httpapi.Principal) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: principal},
			Audit: database, Jobs: spy, JobRecords: database, Scenes: database, ClientPolicies: database,
			Catalog: catalogread.New(database), ImageGalleries: database, GeneratedAssetRoot: t.TempDir()}).Routes()
	}
	user := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "user-123",
		Roles: []string{"user"}}
	gateway := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: httpapi.ProtocolServiceSubject,
		Scopes: []string{"catalog:read"}}
	policy := performJSONRequest(t, handlerFor(user), http.MethodGet, "/api/v1/client-policy", nil, http.StatusOK)
	accountID, _ := policy["accountId"].(string)
	if accountID != "45945dcbdc05a69435ad1835b8ca551c55b08cb238737a0025ace544537ce64e" {
		t.Fatalf("client-policy accountId = %q, want the test vector", accountID)
	}
	open := func(routes http.Handler, actingAccount string) string {
		t.Helper()
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/"+scene.ID, nil)
		request.Header.Set("Authorization", "Bearer credential")
		request.Header.Set("Velvet-API-Version", "v1")
		if actingAccount != "" {
			request.Header.Set(httpapi.ActingAccountHeader, actingAccount)
		}
		routes.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("scene read = %d %s", response.Code, response.Body.String())
		}
		select {
		case call := <-spy.calls:
			return call.account
		case <-time.After(3 * time.Second):
			t.Fatal("the read was not counted as an open")
			return ""
		}
	}
	web, viaGateway := open(handlerFor(user), ""), open(handlerFor(gateway), accountID)
	if web != accountID || viaGateway != accountID {
		t.Fatalf("one user landed in buckets %q (Web) and %q (gateway); want both %q", web, viaGateway, accountID)
	}
}
