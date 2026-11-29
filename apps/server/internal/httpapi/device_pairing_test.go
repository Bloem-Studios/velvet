package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/devicecredential"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

const (
	pairingsPath       = "/api/v1/account/device-pairings"
	approvePath        = "/api/v1/account/device-pairings/quick-connect/approve"
	revokeAllPath      = "/api/v1/account/device-credentials/revoke-all"
	adminCredentials   = "/api/v1/admin/device-credentials"
	pairingCodePattern = `^[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}$`
)

func TestOnlyTheSignedInOwnerMakesPairingCodes(t *testing.T) {
	fixture := newCredentialFixture(t)
	created := expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "owner", nil, nil), http.StatusCreated, "pairing code")
	code, _ := created["code"].(string)
	if !regexp.MustCompile(pairingCodePattern).MatchString(code) || created["expiresAt"] == nil {
		t.Fatalf("pairing code answer = %#v", created)
	}
	events := fixture.auditEvents("device_pairing.create")
	if len(events) != 1 || events[0].Outcome != "succeeded" || !strings.HasPrefix(events[0].Target, "pairing=") ||
		strings.Contains(events[0].Target, strings.ReplaceAll(code, "-", "")) {
		t.Fatalf("create audits = %+v", events)
	}
	// A player acting for its owner, the protocol service and anonymous callers cannot.
	credential := fixture.create(map[string]any{"deviceName": "Living room TV"})
	expectStatus(t, fixture.player(http.MethodPost, pairingsPath, credential, "jellyfin", "192.0.2.1", nil), http.StatusForbidden, "player")
	expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "service", nil, nil), http.StatusForbidden, "protocol service")
	expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "", nil, nil), http.StatusUnauthorized, "anonymous")
	// At most five unused codes.
	for range devicecredential.MaxLivePairingCodes - 1 {
		expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "owner", nil, nil), http.StatusCreated, "more codes")
	}
	limited := expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "owner", nil, nil), http.StatusConflict, "sixth code")
	if limited["error"].(map[string]any)["code"] != "device_pairing_limit" {
		t.Fatalf("sixth code = %#v", limited)
	}
}

func TestApprovingAQuickConnectCodePairsThePlayerWithTheApprover(t *testing.T) {
	fixture := newCredentialFixture(t)
	ctx := context.Background()
	started, err := fixture.service.InitiateQuickConnect(ctx, devicecredential.Client{ClientName: "Swiftfin", DeviceName: "Bedroom TV"})
	if err != nil {
		t.Fatal(err)
	}
	missing := expectStatus(t, fixture.do(http.MethodPost, approvePath, "owner", nil, map[string]any{"code": "abcdef"}),
		http.StatusNotFound, "unknown code")
	if missing["error"].(map[string]any)["code"] != "quick_connect_code_not_found" {
		t.Fatalf("unknown code = %#v", missing)
	}
	expectStatus(t, fixture.do(http.MethodPost, approvePath, "owner", nil, map[string]any{"code": 123456}),
		http.StatusBadRequest, "not a string")
	credential := fixture.create(map[string]any{"deviceName": "Living room TV"})
	expectStatus(t, fixture.player(http.MethodPost, approvePath, credential, "jellyfin", "192.0.2.1", map[string]any{"code": started.Code}),
		http.StatusForbidden, "a player approving")
	approved := expectStatus(t, fixture.do(http.MethodPost, approvePath, "owner", nil,
		map[string]any{"code": started.Code[:3] + "-" + started.Code[3:]}), http.StatusOK, "approve")
	if approved["clientName"] != "Swiftfin" || approved["deviceName"] != "Bedroom TV" {
		t.Fatalf("approval = %#v", approved)
	}
	expectStatus(t, fixture.do(http.MethodPost, approvePath, "other", nil, map[string]any{"code": started.Code}),
		http.StatusNotFound, "a second approval")
	issued, err := fixture.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if issued.Owner.Subject != "alice" {
		t.Fatalf("the player was paired with %q", issued.Owner.Subject)
	}
	listed := expectStatus(t, fixture.do(http.MethodGet, credentialsPath, "owner", nil, nil), http.StatusOK, "list")
	var paired map[string]any
	for _, item := range listed["items"].([]any) {
		if entry := item.(map[string]any); entry["id"] == issued.Credential.ID {
			paired = entry
		}
	}
	if paired == nil || paired["paired"] != true || paired["clientName"] != "Swiftfin" || paired["deviceName"] != "Bedroom TV" {
		t.Fatalf("the owner's list = %#v", listed)
	}
	if events := fixture.auditEvents("device_pairing.approve"); len(events) != 3 {
		t.Fatalf("approve audits = %+v", events)
	}
}

func TestQuickConnectApprovalIsLimitedPerUserAndPerAddress(t *testing.T) {
	fixture := newCredentialFixture(t)
	approve := func(bearer, address string) int {
		response := fixture.doFrom(address, http.MethodPost, approvePath, bearer, map[string]any{"code": "111111"})
		return response.Code
	}
	for attempt := range 10 {
		if code := approve("owner", "192.0.2.50:4000"); code != http.StatusNotFound {
			t.Fatalf("attempt %d = %d", attempt, code)
		}
	}
	response := fixture.doFrom("192.0.2.51:4000", http.MethodPost, approvePath, "owner", map[string]any{"code": "111111"})
	limited := expectStatus(t, response, http.StatusTooManyRequests, "eleventh by one user")
	if limited["error"].(map[string]any)["code"] != "quick_connect_rate_limited" || response.Header().Get("Retry-After") == "" {
		t.Fatalf("limited = %#v", limited)
	}
	if events := fixture.auditEvents("device_pairing.approve"); len(events) == 0 ||
		events[0].Outcome != "rate_limited" && events[len(events)-1].Outcome != "rate_limited" {
		t.Fatalf("approve audits = %+v", events)
	}
	// Another user still has a budget, but not from an address that spent 30.
	extra := map[string]httpapi.Principal{}
	for index := range 4 {
		subject := "user-" + string(rune('a'+index))
		extra[subject] = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: ownerIssuer, Subject: subject, Roles: []string{"user"}}
	}
	fixture = newCredentialFixture(t, fixtureOptions{identities: extra})
	spent := 0
	for _, user := range []string{"user-a", "user-b", "user-c"} {
		for range 10 {
			if code := fixture.doFrom("198.51.100.9:1", http.MethodPost, approvePath, user, map[string]any{"code": "111111"}).Code; code != http.StatusNotFound {
				t.Fatalf("%s from a shared address after %d = %d", user, spent, code)
			}
			spent++
		}
	}
	if code := fixture.doFrom("198.51.100.9:1", http.MethodPost, approvePath, "user-d", map[string]any{"code": "111111"}).Code; code != http.StatusTooManyRequests {
		t.Fatalf("a fresh user from an address that spent its budget = %d", code)
	}
	if code := fixture.doFrom("198.51.100.10:1", http.MethodPost, approvePath, "user-d", map[string]any{"code": "111111"}).Code; code != http.StatusNotFound {
		t.Fatalf("that user from another address = %d", code)
	}
}

func TestSignOutEverywhereRevokesEveryPlayerOfTheAccountOnly(t *testing.T) {
	fixture := newCredentialFixture(t)
	first := fixture.create(map[string]any{"deviceName": "Living room TV"})
	fixture.create(map[string]any{"deviceName": "Bedroom TV"})
	code, err := fixture.service.CreatePairingCode(context.Background(), devicecredential.Owner{Issuer: ownerIssuer, Subject: "alice",
		AccountID: devicecredential.OwnerAccountID(ownerIssuer, "alice")})
	if err != nil {
		t.Fatal(err)
	}
	paired, err := fixture.service.RedeemPairingCode(context.Background(), code.Code, "192.0.2.1", devicecredential.Client{ClientName: "Infuse"})
	if err != nil {
		t.Fatal(err)
	}
	result := fixture.do(http.MethodPost, credentialsPath, "other", nil, map[string]any{"deviceName": "Bob's TV"})
	if result.Code != http.StatusCreated {
		t.Fatalf("bob's credential = %d", result.Code)
	}
	expectStatus(t, fixture.player(http.MethodPost, revokeAllPath, first, "jellyfin", "192.0.2.1", nil), http.StatusForbidden, "a player")
	revoked := expectStatus(t, fixture.do(http.MethodPost, revokeAllPath, "owner", nil, nil), http.StatusOK, "sign out everywhere")
	if revoked["revoked"] != float64(3) {
		t.Fatalf("revoked = %#v", revoked)
	}
	if response := fixture.player(http.MethodGet, currentPath, first, "jellyfin", "192.0.2.1", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("a signed-out player = %d", response.Code)
	}
	if _, err := fixture.service.AuthenticateToken(context.Background(), paired.Token); err == nil {
		t.Fatal("a paired player survived sign out everywhere")
	}
	others := expectStatus(t, fixture.do(http.MethodGet, credentialsPath, "other", nil, nil), http.StatusOK, "bob's list")
	if len(others["items"].([]any)) != 1 {
		t.Fatalf("another account's players were revoked: %#v", others)
	}
	if events := fixture.auditEvents("device_credential.revoke_all"); len(events) != 1 || events[0].Target != "revoked=3" {
		t.Fatalf("revoke-all audits = %+v", events)
	}
}

func TestAdministratorsListAndRevokeEveryAccountsPlayers(t *testing.T) {
	fixture := newCredentialFixture(t)
	mine := fixture.create(map[string]any{"deviceName": "Living room TV"})
	theirs := fixture.do(http.MethodPost, credentialsPath, "other", nil, map[string]any{"deviceName": "Bob's TV"})
	theirID := decodeBody(t, theirs)["credential"].(map[string]any)["id"].(string)
	for _, bearer := range []string{"owner", "service"} {
		expectStatus(t, fixture.do(http.MethodGet, adminCredentials, bearer, nil, nil), http.StatusForbidden, "list as "+bearer)
		expectStatus(t, fixture.do(http.MethodDelete, adminCredentials+"/"+theirID, bearer, nil, nil), http.StatusForbidden, "revoke as "+bearer)
	}
	expectStatus(t, fixture.player(http.MethodGet, adminCredentials, mine, "jellyfin", "192.0.2.1", nil), http.StatusForbidden, "list as a player")
	all := expectStatus(t, fixture.do(http.MethodGet, adminCredentials, "admin", nil, nil), http.StatusOK, "admin list")
	items := all["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("admin list = %#v", all)
	}
	accounts := map[string]string{}
	for _, item := range items {
		entry := item.(map[string]any)
		accounts[entry["id"].(string)] = entry["accountId"].(string)
		if _, leaked := entry["code"]; leaked {
			t.Fatalf("an admin listing carries a code: %#v", entry)
		}
	}
	if accounts[mine.ID] == accounts[theirID] || len(accounts[mine.ID]) != 64 {
		t.Fatalf("accounts = %#v", accounts)
	}
	response := fixture.do(http.MethodDelete, adminCredentials+"/"+theirID, "admin", nil, nil)
	if response.Code != http.StatusNoContent || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("admin revoke = %d", response.Code)
	}
	expectStatus(t, fixture.do(http.MethodDelete, adminCredentials+"/"+theirID, "admin", nil, nil), http.StatusNotFound, "revoke again")
	events := fixture.auditEvents("device_credential.admin_revoke")
	if len(events) != 1 || events[0].Target != "credential="+theirID+" account="+accounts[theirID] {
		t.Fatalf("admin revoke audits = %+v", events)
	}
	left := expectStatus(t, fixture.do(http.MethodGet, adminCredentials, "admin", nil, nil), http.StatusOK, "admin list after")
	if len(left["items"].([]any)) != 1 {
		t.Fatalf("admin list after revoke = %#v", left)
	}
}

func TestAnOwnerSigningInWithoutTheUserRoleIsAudited(t *testing.T) {
	fixture := newCredentialFixture(t)
	credential := fixture.create(map[string]any{"deviceName": "Living room TV"})
	// The identity provider removed alice's user role: her next request revokes her players.
	fixture.do(http.MethodGet, "/api/v1/client-policy", "disabled", nil, nil)
	if response := fixture.player(http.MethodGet, currentPath, credential, "jellyfin", "192.0.2.1", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("a disabled owner's player = %d", response.Code)
	}
	events := fixture.auditEvents("device_credential.revalidate")
	if len(events) != 1 || events[0].Outcome != "owner_disabled" || events[0].Target != "revoked=1" {
		t.Fatalf("revalidation audits = %+v", events)
	}
}

// doFrom is do from another client address.
func (fixture *credentialFixture) doFrom(remote, method, path, bearer string, body any) *httptest.ResponseRecorder {
	fixture.t.Helper()
	encoded, _ := json.Marshal(body)
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	request.RemoteAddr = remote
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearer)
	response := httptest.NewRecorder()
	fixture.routes.ServeHTTP(response, request)
	return response
}

// Each account-wide revocation route ends the pairings the owner made or
// approved before it: neither the pairing code nor the approved QuickConnect
// pairing is redeemed afterwards.
func TestAccountRevocationRoutesEndPairingsMadeBeforeThem(t *testing.T) {
	paths := []struct {
		name   string
		revoke func(fixture *credentialFixture)
	}{
		{"sign out everywhere", func(fixture *credentialFixture) {
			expectStatus(t, fixture.do(http.MethodPost, revokeAllPath, "owner", nil, nil), http.StatusOK, "sign out everywhere")
		}},
		{"administrator", func(fixture *credentialFixture) {
			account := decodeBody(t, fixture.do(http.MethodGet, "/api/v1/client-policy", "owner", nil, nil))["accountId"].(string)
			expectStatus(t, fixture.do(http.MethodPost, "/api/v1/admin/device-credentials/revoke", "admin", nil,
				map[string]any{"accountId": account}), http.StatusOK, "administrator")
		}},
		{"owner without a role", func(fixture *credentialFixture) {
			fixture.do(http.MethodGet, "/api/v1/client-policy", "disabled", nil, nil)
		}},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			fixture := newCredentialFixture(t)
			ctx := context.Background()
			created := expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "owner", nil, nil), http.StatusCreated, "pairing code")
			started, err := fixture.service.InitiateQuickConnect(ctx, devicecredential.Client{ClientName: "Swiftfin"})
			if err != nil {
				t.Fatal(err)
			}
			expectStatus(t, fixture.do(http.MethodPost, approvePath, "owner", nil, map[string]any{"code": started.Code}),
				http.StatusOK, "approve")
			path.revoke(fixture)
			if _, err := fixture.service.RedeemPairingCode(ctx, created["code"].(string), "192.0.2.1",
				devicecredential.Client{ClientName: "Infuse"}); err == nil {
				t.Fatal("a pairing code made before the revocation was redeemed after it")
			}
			if _, err := fixture.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{}); err == nil {
				t.Fatal("a QuickConnect pairing approved before the revocation was redeemed after it")
			}
		})
	}
}

// A paired player that named neither its device nor its app is listed with
// an empty deviceName, which clients label in their own language.
func TestAnUnnamedPairedPlayerHasNoServerChosenName(t *testing.T) {
	fixture := newCredentialFixture(t)
	created := expectStatus(t, fixture.do(http.MethodPost, pairingsPath, "owner", nil, nil), http.StatusCreated, "pairing code")
	if _, err := fixture.service.RedeemPairingCode(context.Background(), created["code"].(string), "192.0.2.1",
		devicecredential.Client{}); err != nil {
		t.Fatal(err)
	}
	listed := expectStatus(t, fixture.do(http.MethodGet, credentialsPath, "owner", nil, nil), http.StatusOK, "list")
	items := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list = %#v", listed)
	}
	if entry := items[0].(map[string]any); entry["deviceName"] != "" || entry["paired"] != true {
		t.Fatalf("an unnamed paired player = %#v", entry)
	}
}
