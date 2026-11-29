package httpapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"

	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

func TestAccountSyncForwardsVersionedIntentAndReportsUnavailableAuthority(t *testing.T) {
	provider := &userDataForwarder{result: userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64)}}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{HomeRails: provider, Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "account-a", Issuer: "https://issuer.example", Roles: []string{"user"}}}})
	body := map[string]any{"target": map[string]any{"kind": "setting", "id": "visual"}, "expectedRevision": provider.result.Sync.Revision, "operationId": "operation-1", "value": map[string]any{"value": map[string]any{"theme": "dark"}}, "clearGeneration": 0}
	result := performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", body, http.StatusOK)
	if result["status"] != "applied" || provider.request.Operation != userdata.OpSyncApply || provider.request.At.IsZero() || provider.request.Sync.OperationID != "operation-1" || provider.subject != extensions.ActorSubject(true, "https://issuer.example", "account-a") {
		t.Fatalf("incorrect sync forwarding: %#v %#v", result, provider.request)
	}
	provider.err = userdata.ErrUpgradeRequired
	errorBody := performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", body, http.StatusServiceUnavailable)
	if apiErrorCode(errorBody) != "user_data_upgrade_required" {
		t.Fatal(errorBody)
	}
	provider.err = nil
	body["expectedRevision"] = "unobserved"
	performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", body, http.StatusBadRequest)
	provider.result = userdata.Result{Sync: &userdata.SyncResult{Status: "read", Revision: "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64), Value: []byte("null")}}
	performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/read", map[string]any{"target": map[string]any{"kind": "setting", "id": "visual"}}, http.StatusOK)
}

// A settings read or write made for another account than the signed-in one is
// refused before the provider is invoked: a session shared between
// tabs can switch account before every tab notices.
func TestSettingsWritesForAnotherAccountAreRefusedBeforeTheProvider(t *testing.T) {
	revision := "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64)
	provider := &userDataForwarder{result: userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: revision}}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{HomeRails: provider, Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "bob", Issuer: "https://issuer.example", Roles: []string{"user"}}}})
	account := func(subject string) string {
		sum := sha256.Sum256([]byte(subject))
		return hex.EncodeToString(sum[:])
	}
	alice, bob := account("oidc\x00https://issuer.example\x00alice"), account("oidc\x00https://issuer.example\x00bob")
	apply := func(expected string) map[string]any {
		return map[string]any{"target": map[string]any{"kind": "setting", "id": "visual"}, "expectedRevision": revision, "operationId": "operation-1",
			"value": map[string]any{"value": map[string]any{"thumbnailSize": "large"}}, "expectedAccount": expected, "clearGeneration": 0}
	}
	cases := []struct {
		name, method, path string
		body               map[string]any
	}{
		{"apply", http.MethodPost, "/api/v1/account-sync/apply", apply(alice)},
		{"read", http.MethodPost, "/api/v1/account-sync/read", map[string]any{"target": map[string]any{"kind": "setting", "id": "visual"}, "expectedAccount": alice}},
		{"put", http.MethodPut, withGeneration("/api/v1/user-settings/visual"), map[string]any{"value": map[string]any{"thumbnailSize": "large"}, "expectedAccount": alice}},
	}
	for _, item := range cases {
		provider.request = userdata.Request{}
		result := performJSONRequest(t, handler.Routes(), item.method, item.path, item.body, http.StatusConflict)
		if apiErrorCode(result) != "account_mismatch" || provider.request.Operation != "" {
			t.Fatalf("%s for another account: %#v, provider saw %#v", item.name, result, provider.request)
		}
	}
	performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", apply(bob), http.StatusOK)
	if provider.request.Operation != userdata.OpSyncApply || provider.request.Sync.OperationID != "operation-1" {
		t.Fatalf("the signed-in account's write was not forwarded: %#v", provider.request)
	}
	// An omitted account keeps the previous behaviour; a malformed or empty one is refused
	// before the provider too.
	provider.request = userdata.Request{}
	omitted := apply(bob)
	delete(omitted, "expectedAccount")
	performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", omitted, http.StatusOK)
	if provider.request.Operation != userdata.OpSyncApply {
		t.Fatalf("a write without an expected account was not forwarded: %#v", provider.request)
	}
	for _, malformed := range []any{"not-an-account", "", nil, 42} {
		provider.request = userdata.Request{}
		body := apply("")
		body["expectedAccount"] = malformed
		performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", body, http.StatusBadRequest)
		if provider.request.Operation != "" {
			t.Fatalf("a malformed expected account %#v reached the provider: %#v", malformed, provider.request)
		}
	}
	// A present null is not an omitted account on the settings PUT either.
	provider.request = userdata.Request{}
	performJSONRequest(t, handler.Routes(), http.MethodPut, withGeneration("/api/v1/user-settings/visual"),
		map[string]any{"value": map[string]any{"thumbnailSize": "large"}, "expectedAccount": nil}, http.StatusBadRequest)
	if provider.request.Operation != "" {
		t.Fatalf("a null expected account reached the provider: %#v", provider.request)
	}
	// The identity is compared exactly: a subject that differs only in spaces is another account.
	provider.request = userdata.Request{}
	performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply",
		apply(account("oidc\x00https://issuer.example\x00bob ")), http.StatusConflict)
	if provider.request.Operation != "" {
		t.Fatalf("a whitespace-different account reached the provider: %#v", provider.request)
	}
	// The settings read and removal take it as a query parameter.
	provider.result = userdata.Result{Setting: &userdata.Setting{Value: []byte(`{"thumbnailSize":"large"}`), UpdatedAt: time.Now()}}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		provider.request = userdata.Request{}
		result := performJSONRequest(t, handler.Routes(), method, withGeneration("/api/v1/user-settings/visual?expectedAccount="+alice), nil, http.StatusConflict)
		if apiErrorCode(result) != "account_mismatch" || provider.request.Operation != "" {
			t.Fatalf("%s for another account: %#v, provider saw %#v", method, result, provider.request)
		}
	}
	performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/user-settings/visual?expectedAccount="+bob, nil, http.StatusOK)
	if provider.request.Operation != userdata.OpGetSetting {
		t.Fatalf("the signed-in account's read was not forwarded: %#v", provider.request)
	}

	// A device principal is named by "device" NUL its id, taken exactly as it is.
	device := &userDataForwarder{result: userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: revision}}}
	deviceHandler := httpapi.NewTestHandler(t, httpapi.Dependencies{HomeRails: device, Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "living-room", Scopes: []string{"catalog:read"}}}})
	performJSONRequest(t, deviceHandler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", apply(account("device\x00living-room")), http.StatusOK)
	if device.request.Operation != userdata.OpSyncApply {
		t.Fatalf("the device's own write was not forwarded: %#v", device.request)
	}
	device.request = userdata.Request{}
	performJSONRequest(t, deviceHandler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", apply(bob), http.StatusConflict)
	if device.request.Operation != "" {
		t.Fatalf("another account's write reached the device's provider: %#v", device.request)
	}
}

// Core and the web gateway name an OIDC account from the same access-token claims.
// The gateway publishes its value on /auth/user and the browser sends it back
// as expectedAccount, so the two must agree byte for byte; both test the shared cases in
// api/fixtures/account-pin-cases.json.
func TestAccountPinCasesNameTheAccountCoreVerifies(t *testing.T) {
	raw, err := os.ReadFile("../../api/fixtures/account-pin-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name       string  `json:"name"`
			Claims     string  `json:"claims"`
			AccountPin *string `json:"accountPin"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || len(fixture.Cases) == 0 {
		t.Fatalf("account pin cases: %v", err)
	}
	revision := "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64)
	for _, item := range fixture.Cases {
		// The claims as Core's access-token verifier decodes them: iss and sub as strings.
		var claims struct {
			Issuer  string `json:"iss"`
			Subject string `json:"sub"`
		}
		decoded := json.Unmarshal([]byte(item.Claims), &claims) == nil
		if item.AccountPin == nil {
			if decoded && strings.TrimSpace(claims.Subject) != "" && claims.Issuer != "" {
				t.Fatalf("%s: Core admits a principal the gateway names no account for", item.Name)
			}
			continue
		}
		if !decoded {
			t.Fatalf("%s: the claims do not decode", item.Name)
		}
		provider := &userDataForwarder{result: userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: revision}}}
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{HomeRails: provider, Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: claims.Issuer, Subject: claims.Subject, Roles: []string{"user"}}}})
		body := map[string]any{"target": map[string]any{"kind": "setting", "id": "visual"}, "expectedRevision": revision, "operationId": "operation-1",
			"value": map[string]any{"value": map[string]any{"thumbnailSize": "large"}}, "expectedAccount": *item.AccountPin, "clearGeneration": 0}
		performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/v1/account-sync/apply", body, http.StatusOK)
		if provider.request.Operation != userdata.OpSyncApply {
			t.Fatalf("%s: the pinned write was not forwarded", item.Name)
		}
	}
}
