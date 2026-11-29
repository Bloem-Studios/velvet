package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type failingAuditStore struct{}

type acceptingAuditStore struct{}

func (acceptingAuditStore) RecordAuthorizationAuditEvent(context.Context,
	storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	return storage.AuthorizationAuditEvent{}, nil
}

func (acceptingAuditStore) ListAuthorizationAuditEvents(context.Context,
	int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, nil
}

func (failingAuditStore) RecordAuthorizationAuditEvent(context.Context,
	storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	return storage.AuthorizationAuditEvent{}, errors.New("audit unavailable")
}

func (failingAuditStore) ListAuthorizationAuditEvents(context.Context,
	int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, errors.New("audit unavailable")
}

func TestAdministrativeCommandFailsClosedBeforeMutationWhenAuditIsUnavailable(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{
		DSN: storagetest.DSN(t),
	})
	if err != nil {
		t.Fatalf("open audit failure fixture: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries: database,
		Audit:     failingAuditStore{},
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "admin-1", Roles: []string{"admin"},
		}},
	})

	created := httptest.NewRecorder()
	handler.Routes().ServeHTTP(created, httptest.NewRequest(http.MethodPost, "/api/v1/libraries",
		strings.NewReader(`{"name":"Must Not Exist"}`)))
	if created.Code != http.StatusServiceUnavailable {
		t.Fatalf("unsafe command did not fail closed: %d %s", created.Code, created.Body.String())
	}

	listed := httptest.NewRecorder()
	handler.Routes().ServeHTTP(listed, httptest.NewRequest(http.MethodGet, "/api/v1/libraries", nil))
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if listed.Code != http.StatusOK || json.NewDecoder(listed.Body).Decode(&page) != nil || len(page.Items) != 1 {
		t.Fatalf("command mutated storage before audit: %d %#v %s", listed.Code, page, listed.Body.String())
	}
}

func TestBootstrapAdministratorDeviceCanPerformAuditedLocalSetup(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{
		DSN: storagetest.DSN(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries: database,
		Audit:     database,
		Identity: httpapi.NewBearerIdentityResolver(nil,
			"0123456789abcdef0123456789abcdef", "server:admin"),
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/libraries",
		strings.NewReader(`{"name":"Release Candidate"}`))
	request.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("bootstrap administrator could not create a library: %d %s", response.Code, response.Body.String())
	}
	events, err := database.ListAuthorizationAuditEvents(context.Background(), 10)
	if err != nil || len(events) < 2 || events[0].Outcome != "succeeded" {
		t.Fatalf("bootstrap administrator command was not audited: %#v, %v", events, err)
	}
}

func TestAdminCommandCreatesRedactedAuditEventThroughPublicSeam(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{
		DSN: storagetest.DSN(t),
	})
	if err != nil {
		t.Fatalf("open audit fixture: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries: database,
		Audit:     database,
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "private-idp-subject", Roles: []string{"admin"},
		}},
	})

	created := httptest.NewRecorder()
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/libraries",
		strings.NewReader(`{"name":"Audited"}`))
	createRequest.Header.Set("X-Request-ID", "audit-request-1")
	handler.Routes().ServeHTTP(created, createRequest)
	if created.Code != http.StatusCreated {
		t.Fatalf("create audited library: %d: %s", created.Code, created.Body.String())
	}

	listed := httptest.NewRecorder()
	handler.Routes().ServeHTTP(listed, httptest.NewRequest(http.MethodGet, "/api/v1/audit/events?limit=20", nil))
	if listed.Code != http.StatusOK {
		t.Fatalf("list audit events: %d: %s", listed.Code, listed.Body.String())
	}
	var response struct {
		Items []struct {
			Action             string `json:"action"`
			Outcome            string `json:"outcome"`
			ActorSubjectDigest string `json:"actorSubjectDigest"`
			RequestID          string `json:"requestId"`
		} `json:"items"`
	}
	if err := json.NewDecoder(listed.Body).Decode(&response); err != nil {
		t.Fatalf("decode audit events: %v", err)
	}
	if len(response.Items) != 2 || response.Items[0].Action != "POST /api/v1/libraries" ||
		response.Items[0].Outcome != "succeeded" || response.Items[1].Outcome != "attempted" ||
		len(response.Items[0].ActorSubjectDigest) != 64 ||
		response.Items[0].ActorSubjectDigest == "private-idp-subject" ||
		response.Items[0].RequestID != "audit-request-1" {
		t.Fatalf("administrative audit event was missing or unsafe: %#v", response.Items)
	}
}

func TestAuthorizationPolicyKeepsAdministrativeReadsOutOfCatalogScopes(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		principal httpapi.Principal
		want      int
	}{
		{name: "user may not inspect sources", path: "/api/v1/library-sources",
			principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user", Roles: []string{"user"}}, want: http.StatusForbidden},
		{name: "catalog device may not inspect jobs", path: "/api/v1/libraries/library-1/jobs",
			principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "device", Scopes: []string{"catalog:read", "catalog:write"}}, want: http.StatusForbidden},
		{name: "catalog device may not inspect audit", path: "/api/v1/audit/events",
			principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "device", Scopes: []string{"catalog:read", "catalog:write"}}, want: http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Identity: identityResolverStub{principal: test.principal},
			})
			response := httptest.NewRecorder()
			handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != test.want {
				t.Fatalf("expected %d, got %d: %s", test.want, response.Code, response.Body.String())
			}
		})
	}
}

func TestAdministrativeAuditRecordsFailedResult(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open failed audit fixture: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries: database,
		Audit:     database,
		Identity:  identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
	})

	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/libraries", strings.NewReader(`{"name":""}`)))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid command to fail: %d %s", response.Code, response.Body.String())
	}
	events, err := database.ListAuthorizationAuditEvents(context.Background(), 10)
	if err != nil || len(events) != 2 || events[0].Outcome != "failed" || events[1].Outcome != "attempted" {
		t.Fatalf("failed command audit was incomplete: %#v %v", events, err)
	}
}

func TestLibraryCommandsEnforceTwoRoleAuthorizationAtPublicSeam(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{
		DSN: storagetest.DSN(t),
	})
	if err != nil {
		t.Fatalf("open authorization fixture: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	tests := []struct {
		name       string
		method     string
		body       string
		principal  httpapi.Principal
		resolveErr error
		wantStatus int
	}{
		{name: "user reads catalog libraries", method: http.MethodGet,
			principal:  httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-1", Roles: []string{"user"}},
			wantStatus: http.StatusOK},
		{name: "user cannot create a library", method: http.MethodPost, body: `{"name":"Denied"}`,
			principal:  httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-1", Roles: []string{"user"}},
			wantStatus: http.StatusForbidden},
		{name: "admin creates a library", method: http.MethodPost, body: `{"name":"Authorized"}`,
			principal:  httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin-1", Roles: []string{"admin"}},
			wantStatus: http.StatusCreated},
		{name: "unmapped identity is denied", method: http.MethodGet,
			principal:  httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "unknown", Roles: []string{"viewer"}},
			wantStatus: http.StatusForbidden},
		{name: "missing identity is challenged", method: http.MethodGet,
			resolveErr: httpapi.ErrUnauthenticated, wantStatus: http.StatusUnauthorized},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Libraries: database,
				Audit:     database,
				Identity:  identityResolverStub{principal: test.principal, err: test.resolveErr},
			})
			response := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, "/api/v1/libraries", strings.NewReader(test.body))

			handler.Routes().ServeHTTP(response, request)

			if response.Code != test.wantStatus {
				t.Fatalf("expected %d, got %d: %s", test.wantStatus, response.Code, response.Body.String())
			}
		})
	}
}

type oidcVerifierStub struct {
	claims httpapi.OIDCIdentityClaims
}

func (stub oidcVerifierStub) VerifyAccessToken(context.Context, string) (httpapi.OIDCIdentityClaims, error) {
	return stub.claims, nil
}

type identityResolverStub struct {
	principal httpapi.Principal
	err       error
}

func TestBearerIdentityResolverClassifiesOIDCAndDeviceCredentials(t *testing.T) {
	resolver := httpapi.NewBearerIdentityResolver(oidcVerifierStub{claims: httpapi.OIDCIdentityClaims{
		Subject: "oidc-user", Roles: []string{"admin"}, Scopes: []string{"catalog:read"},
	}}, "0123456789abcdef0123456789abcdef")

	deviceRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	deviceRequest.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	device, err := resolver.ResolveIdentity(deviceRequest)
	if err != nil || device.Kind != httpapi.PrincipalDeviceToken || device.Subject == "" {
		t.Fatalf("resolve device token: %#v, %v", device, err)
	}

	oidcRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	oidcRequest.Header.Set("Authorization", "Bearer signed-oidc-token")
	oidc, err := resolver.ResolveIdentity(oidcRequest)
	if err != nil || oidc.Kind != httpapi.PrincipalOIDCUser || oidc.Subject != "oidc-user" || len(oidc.Roles) != 1 {
		t.Fatalf("resolve OIDC token: %#v, %v", oidc, err)
	}
}

func TestBearerIdentityResolverAcceptsDedicatedProtocolServiceToken(t *testing.T) {
	resolver := httpapi.NewBearerIdentityResolver(nil, "")
	resolver.AddDeviceToken("protocol-service", "abcdef0123456789abcdef0123456789", "catalog:read", "media:download")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	request.Header.Set("Authorization", "Bearer abcdef0123456789abcdef0123456789")
	principal, err := resolver.ResolveIdentity(request)
	if err != nil {
		t.Fatalf("resolve protocol service: %v", err)
	}
	if principal.Subject != "protocol-service" || !slices.Contains(principal.Scopes, "catalog:read") ||
		!slices.Contains(principal.Scopes, "media:download") {
		t.Fatalf("unexpected protocol principal: %#v", principal)
	}
}

func (stub identityResolverStub) ResolveIdentity(*http.Request) (httpapi.Principal, error) {
	return stub.principal, stub.err
}

func TestCanonicalSceneCommandAuthorization(t *testing.T) {
	tests := []struct {
		name       string
		principal  httpapi.Principal
		resolveErr error
		wantStatus int
	}{
		{name: "OIDC user role", principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-1", Roles: []string{"user"}}, wantStatus: http.StatusOK},
		{name: "admin role", principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin-1", Roles: []string{"admin"}}, wantStatus: http.StatusOK},
		{name: "device token with catalog scope", principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "device-1", Scopes: []string{"catalog:read"}}, wantStatus: http.StatusOK},
		{name: "OIDC user without catalog scope", principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-2"}, wantStatus: http.StatusForbidden},
		{name: "missing credentials", resolveErr: httpapi.ErrUnauthenticated, wantStatus: http.StatusUnauthorized},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Catalog: catalogread.New(canonicalSceneStoreStub{graph: storage.CanonicalSceneGraph{
					Library: storage.Library{ID: "library-1", Name: "Collection"},
					Scene:   storage.Scene{ID: "scene-1", LibraryID: "library-1", Title: "Canonical"},
				}}),
				Identity: identityResolverStub{principal: test.principal, err: test.resolveErr},
			})
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/scene-1", nil)

			handler.Routes().ServeHTTP(response, request)

			if response.Code != test.wantStatus {
				t.Fatalf("expected %d, got %d: %s", test.wantStatus, response.Code, response.Body.String())
			}
		})
	}
}
