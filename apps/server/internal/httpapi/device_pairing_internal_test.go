package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/devicecredential"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// Tests of the Core functions protocol hosts call. No public
// route reaches them yet, so they are exercised directly.

const pairingTestIssuer = "https://issuer.example"

type pairingHarness struct {
	t        *testing.T
	handler  *Handler
	database *storage.Database
	service  *devicecredential.Service
	now      time.Time
	owner    Principal
}

func newPairingHarness(t *testing.T) *pairingHarness {
	t.Helper()
	database := storagetest.Open(t)
	service, err := devicecredential.New(database, []byte("fedcba9876543210fedcba9876543210"), "production", 0)
	if err != nil {
		t.Fatal(err)
	}
	harness := &pairingHarness{t: t, database: database, service: service, now: time.Now().UTC().Truncate(time.Second),
		owner: Principal{Kind: PrincipalOIDCUser, Issuer: pairingTestIssuer, Subject: "alice", Roles: []string{"user", "admin"},
			Scopes: []string{"media:download"}}}
	service.SetClock(func() time.Time { return harness.now })
	harness.handler = NewTestHandler(t, Dependencies{Audit: database, ClientPolicies: database, DeviceCredentials: service})
	return harness
}

func (harness *pairingHarness) request(path string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = "192.0.2.10:5000"
	// The request middleware names every request; audit rows carry it.
	return request.WithContext(context.WithValue(request.Context(), requestIDContextKey{}, "test-request"))
}

// pair redeems a fresh pairing code for the owner and returns the token.
func (harness *pairingHarness) pair() devicecredential.IssuedToken {
	harness.t.Helper()
	code, err := harness.service.CreatePairingCode(context.Background(), harness.handler.deviceOwner(harness.owner))
	if err != nil {
		harness.t.Fatal(err)
	}
	issued, err := harness.handler.redeemDevicePairing(harness.request("/"), RedeemPairingCodeVia, code.Code, "198.51.100.4",
		devicecredential.Client{ClientName: "Infuse", DeviceName: "Living room"})
	if err != nil {
		harness.t.Fatal(err)
	}
	return issued
}

func (harness *pairingHarness) audits(action string) []storage.AuthorizationAuditEvent {
	harness.t.Helper()
	events, err := harness.database.ListAuthorizationAuditEvents(context.Background(), 200)
	if err != nil {
		harness.t.Fatal(err)
	}
	var matched []storage.AuthorizationAuditEvent
	for _, event := range events {
		if event.Action == action {
			matched = append(matched, event)
		}
	}
	return matched
}

func TestATokenAuthenticatesAsItsOwnersOrdinaryUserDevice(t *testing.T) {
	harness := newPairingHarness(t)
	issued := harness.pair()
	principal, err := harness.handler.authenticateDeviceToken(harness.request("/"), issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Kind != PrincipalUserDevice || principal.Issuer != pairingTestIssuer || principal.Subject != "alice" ||
		principal.CredentialID != issued.Credential.ID {
		t.Fatalf("principal = %+v", principal)
	}
	// RoleUser only, whatever the owner's own roles and scopes: the owner is an administrator here.
	if len(principal.Roles) != 1 || principal.Roles[0] != string(RoleUser) || containsValue(principal.Scopes, "media:download") {
		t.Fatalf("roles %v scopes %v", principal.Roles, principal.Scopes)
	}
	// Per-user data uses the OIDC session's pseudonym, account and identity digest.
	ownerSubject, ownerRole := harness.handler.accountActor(Principal{Kind: PrincipalOIDCUser, Issuer: pairingTestIssuer,
		Subject: "alice", Roles: []string{"user"}})
	deviceSubject, deviceRole := harness.handler.accountActor(principal)
	if deviceSubject != ownerSubject || deviceRole != "user" || ownerRole != "user" {
		t.Fatalf("user data actor %q (%s), the owner's session %q (%s)", deviceSubject, deviceRole, ownerSubject, ownerRole)
	}
	if PrincipalIdentityDigest(principal) != PrincipalIdentityDigest(harness.owner) ||
		principalAccount(principal) != principalAccount(harness.owner) {
		t.Fatal("a paired player does not share its owner's account")
	}
	for _, command := range []Command{CommandAdmin, CommandWriteCatalog, CommandTriggerScan, CommandUseExtension} {
		request := harness.request("/").WithContext(withPrincipal(principal))
		if _, err := harness.handler.authorizePrincipal(request, command); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s as a paired player = %v, want forbidden", command, err)
		}
	}
	read := harness.request("/").WithContext(withPrincipal(principal))
	if _, err := harness.handler.authorizePrincipal(read, CommandReadCatalog); err != nil {
		t.Fatalf("catalog read = %v", err)
	}
	for _, bad := range []string{"", "nope", strings.Repeat("0", 64)} {
		if _, err := harness.handler.authenticateDeviceToken(harness.request("/"), bad); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("token %q = %v", bad, err)
		}
	}
}

func TestAPlayerDownloadsOnlyWhileItsOwnersPolicyAllows(t *testing.T) {
	harness := newPairingHarness(t)
	principal, err := harness.handler.authenticateDeviceToken(harness.request("/"), harness.pair().Token)
	if err != nil {
		t.Fatal(err)
	}
	download := func(path string) error {
		request := harness.request(path).WithContext(withPrincipal(principal))
		_, err := harness.handler.authorizePrincipal(request, CommandDownloadOriginal)
		return err
	}
	if err := download("/api/v1/scenes/s/renditions/r/original"); err != nil {
		t.Fatalf("download under the default policy = %v", err)
	}
	ctx := context.Background()
	no := false
	subject := storage.SubjectDigest("alice")
	if _, err := harness.database.UpsertClientPolicyScope(ctx, "production", "subject", subject,
		storage.ClientPolicyPatch{DownloadsAllowed: &no}, 0); err != nil {
		t.Fatal(err)
	}
	if err := download("/api/v1/scenes/s/renditions/r/original"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("download with downloads off for the owner = %v", err)
	}
	// Original media off also ends downloads; a library scope applies to its own library only.
	yes := true
	scope, err := harness.database.ListClientPolicyScopes(ctx, "production")
	if err != nil || len(scope) != 1 {
		t.Fatalf("scopes = %+v %v", scope, err)
	}
	if _, err := harness.database.UpsertClientPolicyScope(ctx, "production", "subject", subject,
		storage.ClientPolicyPatch{DownloadsAllowed: &yes}, scope[0].Revision); err != nil {
		t.Fatal(err)
	}
	library := "00000000-0000-4000-8000-000000000001"
	if _, err := harness.database.UpsertClientPolicyScope(ctx, "production", "library", library,
		storage.ClientPolicyPatch{OriginalMediaAllowed: &no}, 0); err != nil {
		t.Fatal(err)
	}
	if err := download("/api/v1/libraries/" + library + "/scenes"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("download in a library without original media = %v", err)
	}
	if err := download("/api/v1/scenes/s/renditions/r/original"); err != nil {
		t.Fatalf("download outside that library = %v", err)
	}
	// Offline grants stay with the owner's native apps.
	response := httptest.NewRecorder()
	request := harness.request("/api/v1/offline-authorization").WithContext(withPrincipal(principal))
	harness.handler.offlineAuthorizationContext(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("offline authorization for a player = %d", response.Code)
	}
}

func TestOwnerRevalidationFailuresAreAuditedOncePerCredential(t *testing.T) {
	harness := newPairingHarness(t)
	issued := harness.pair()
	harness.now = harness.now.Add(devicecredential.DefaultOwnerRevalidation + time.Hour)
	for range 5 {
		if _, err := harness.handler.authenticateDeviceToken(harness.request("/"), issued.Token); !errors.Is(err, errDeviceCredentialUnusable) {
			t.Fatalf("owner-stale token = %v", err)
		}
	}
	events := harness.audits("device_credential.revalidate")
	if len(events) != 1 || events[0].Outcome != "failed" ||
		events[0].Target != "credential="+issued.Credential.ID+" reason=owner_stale" {
		t.Fatalf("revalidation audits = %+v", events)
	}
	if strings.Contains(events[0].Target, issued.Token) {
		t.Fatal("the audit row holds the token")
	}
}

func TestQuickConnectThroughTheProtocolHostFunctions(t *testing.T) {
	harness := newPairingHarness(t)
	request := harness.request("/")
	started, err := harness.handler.initiateQuickConnect(request, "198.51.100.4", devicecredential.Client{ClientName: "Swiftfin"})
	if err != nil {
		t.Fatal(err)
	}
	if approved, err := harness.handler.quickConnectStatus(request, started.Secret); err != nil || approved {
		t.Fatalf("status = %v %v", approved, err)
	}
	if _, err := harness.handler.redeemDevicePairing(request, RedeemQuickConnectVia, started.Secret, "198.51.100.4",
		devicecredential.Client{}); !errors.Is(err, ErrDevicePairingRefused) {
		t.Fatalf("redeem before approval = %v", err)
	}
	if _, err := harness.service.ApproveQuickConnect(context.Background(), harness.handler.deviceOwner(harness.owner), started.Code); err != nil {
		t.Fatal(err)
	}
	if approved, err := harness.handler.quickConnectStatus(request, started.Secret); err != nil || !approved {
		t.Fatalf("status after approval = %v %v", approved, err)
	}
	issued, err := harness.handler.redeemDevicePairing(request, RedeemQuickConnectVia, started.Secret, "198.51.100.4",
		devicecredential.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := harness.handler.quickConnectStatus(request, started.Secret); !errors.Is(err, ErrDevicePairingRefused) {
		t.Fatalf("status after redemption = %v", err)
	}
	redeemed := harness.audits("device_pairing.redeem")
	if len(redeemed) != 1 || redeemed[0].Outcome != "succeeded" || redeemed[0].ActorKind != "device_token" ||
		!strings.Contains(redeemed[0].Target, "credential="+issued.Credential.ID) || strings.Contains(redeemed[0].Target, issued.Token) {
		t.Fatalf("redeem audits = %+v", redeemed)
	}
	// The player signs out: the calling credential is revoked and audited.
	principal, err := harness.handler.authenticateDeviceToken(request, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := harness.handler.revokeCallingDeviceCredential(request, principal); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.handler.authenticateDeviceToken(request, issued.Token); !errors.Is(err, errDeviceCredentialUnusable) {
		t.Fatalf("after sign-out = %v", err)
	}
	if events := harness.audits("device_credential.revoke"); len(events) != 1 {
		t.Fatalf("revoke audits = %+v", events)
	}
	if err := harness.handler.revokeCallingDeviceCredential(request, harness.owner); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an OIDC session revoking a calling credential = %v", err)
	}
}

func TestQuickConnectInitiationIsLimitedPerAddress(t *testing.T) {
	harness := newPairingHarness(t)
	request := harness.request("/")
	for attempt := range quickConnectInitiateBurst {
		if _, err := harness.handler.initiateQuickConnect(request, "2001:db8:1:2::5", devicecredential.Client{}); err != nil {
			t.Fatalf("start %d = %v", attempt, err)
		}
	}
	// Another address in the same /64 shares the budget; another /64 does not.
	if _, err := harness.handler.initiateQuickConnect(request, "2001:db8:1:2::99", devicecredential.Client{}); !errors.Is(err, ErrQuickConnectRateLimited) {
		t.Fatalf("one start too many = %v", err)
	}
	if _, err := harness.handler.initiateQuickConnect(request, "2001:db8:1:3::5", devicecredential.Client{}); err != nil {
		t.Fatalf("another /64 = %v", err)
	}
	if _, err := harness.handler.initiateQuickConnect(request, "198.51.100.4", devicecredential.Client{}); err != nil {
		t.Fatalf("another address = %v", err)
	}
}

func TestWrongPairingCodesAreThrottledAndBurstsAudited(t *testing.T) {
	harness := newPairingHarness(t)
	request := harness.request("/")
	var throttled bool
	for range 15 {
		_, err := harness.handler.redeemDevicePairing(request, RedeemPairingCodeVia, "zzzz-zzzz-zzzz", "203.0.113.5", devicecredential.Client{})
		var failure *deviceCredentialFailure
		if errors.As(err, &failure) && failure.status == http.StatusTooManyRequests {
			throttled = true
			break
		}
		if !errors.Is(err, ErrDevicePairingRefused) {
			t.Fatalf("wrong code = %v", err)
		}
	}
	if !throttled {
		t.Fatal("wrong pairing codes were never throttled")
	}
	bursts := harness.audits("device_pairing.redeem")
	if len(bursts) == 0 || bursts[0].Outcome != "failure_burst" || strings.Contains(bursts[0].Target, "203.0.113.5") {
		t.Fatalf("burst audits = %+v", bursts)
	}
	if _, err := harness.handler.redeemDevicePairing(request, "password", "x", "203.0.113.6", devicecredential.Client{}); !errors.Is(err, ErrDevicePairingRefused) {
		t.Fatalf("an unknown route = %v", err)
	}
}

func withPrincipal(principal Principal) context.Context {
	return context.WithValue(context.WithValue(context.Background(), requestIDContextKey{}, "test-request"),
		principalContextKey{}, principal)
}
