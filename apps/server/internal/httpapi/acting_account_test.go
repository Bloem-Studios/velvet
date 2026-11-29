package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// openSceneAs opens the scene's details as principal with the given
// Velvet-Acting-Account header ("" for none) and returns the account the
// lookup on open was queued for.
func openSceneAs(t *testing.T, principal httpapi.Principal, actingAccount string) string {
	t.Helper()
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	recorder := &sceneOpenRecorder{Service: service, calls: make(chan [2]string, 4), release: make(chan struct{})}
	t.Cleanup(func() { close(recorder.release) })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: principal},
		Audit: database, Jobs: recorder, JobRecords: database, Scenes: database,
		Catalog: catalogread.New(database), ImageGalleries: database, GeneratedAssetRoot: t.TempDir()})
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/"+scene.ID, nil)
	request.Header.Set("Authorization", "Bearer credential")
	request.Header.Set("Velvet-API-Version", "v1")
	if actingAccount != "" {
		request.Header.Set(httpapi.ActingAccountHeader, actingAccount)
	}
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("scene read = %d %s", response.Code, response.Body.String())
	}
	select {
	case call := <-recorder.calls:
		return call[1]
	case <-time.After(500 * time.Millisecond):
		return "" // not an open
	}
}

var (
	ownerA = strings.Repeat("a", 64)
	ownerB = strings.Repeat("b", 64)
)

// The gateway's catalog reads for two players' owners, made with its own
// service credential, land in the two owners' buckets, not one shared one.
func TestGatewayOpensForTwoOwnersUseSeparateBuckets(t *testing.T) {
	for _, gateway := range []httpapi.Principal{
		{Kind: httpapi.PrincipalDeviceToken, Subject: httpapi.ProtocolServiceSubject, Scopes: []string{"catalog:read"}},
		{Kind: httpapi.PrincipalDeviceToken, Subject: httpapi.BootstrapDeviceSubject, Scopes: []string{"catalog:read"}},
	} {
		first, second := openSceneAs(t, gateway, ownerA), openSceneAs(t, gateway, ownerB)
		if first != ownerA || second != ownerB {
			t.Fatalf("%s opens for two owners used buckets %q and %q", gateway.Subject, first, second)
		}
		// A read naming nobody is the gateway's own hydration, not an open
		// (TestGatewayHydrationReadIsNotASceneOpen).
		if unnamed := openSceneAs(t, gateway, ""); unnamed != "" {
			t.Fatalf("%s read without an acting account counted as an open for %q", gateway.Subject, unnamed)
		}
	}
}

// Only the gateway's service credentials may name the acting account. A
// person or a player sending the header opens as themselves; another service
// credential, and the gateway with a malformed value, open nothing.
func TestActingAccountHeaderCannotBeSpoofed(t *testing.T) {
	for _, caller := range []httpapi.Principal{
		{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "viewer", Roles: []string{"user"}},
		{Kind: httpapi.PrincipalUserDevice, Issuer: "https://issuer.example", Subject: "player-owner", Roles: []string{"user"}},
	} {
		if got := openSceneAs(t, caller, ownerA); got != httpapi.PrincipalIdentityDigest(caller) {
			t.Fatalf("%s/%s with the header opened for %q, want itself", caller.Kind, caller.Subject, got)
		}
	}
	automation := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "automation-service",
		Scopes: []string{"catalog:read"}}
	if got := openSceneAs(t, automation, ownerA); got != "" {
		t.Fatalf("another service credential opened for %q with the header", got)
	}
	gateway := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: httpapi.ProtocolServiceSubject,
		Scopes: []string{"catalog:read"}}
	for _, malformed := range []string{"short", strings.Repeat("A", 64), strings.Repeat("a", 65)} {
		if got := openSceneAs(t, gateway, malformed); got != "" {
			t.Fatalf("a malformed acting account %q opened for %q", malformed, got)
		}
	}
}
