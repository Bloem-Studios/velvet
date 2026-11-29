package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/devicecredential"
	"github.com/Velvet-Project/velvet-server/internal/gatewaypeer"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Paired media players (Jellyfin plan piece 2). The signed-in
// owner makes pairing codes and approves QuickConnect codes here; protocol
// hosts (piece 3) start QuickConnect pairings, redeem pairings and verify a
// player's token through the functions at the end of this file, which no
// public route reaches yet.

// Admission for pairing. Approvals are budgeted per principal and per
// client address; behind the Web gateway every browser shares the gateway's
// address, so Core leaves the per-address budget of gateway requests to the
// gateway (its deviceApproval admission), as for personalization PINs.
// QuickConnect initiation is anonymous: budgeted per player address.
const (
	quickConnectApproveBurst        = 10
	quickConnectApproveAddressBurst = 30
	quickConnectInitiateBurst       = 10
	devicePairingRefill             = 15 * time.Minute
	maxDevicePairingRateKeys        = 10_000

	// ownerRevalidationNoticeInterval bounds revalidation-failure audit rows
	// to one per credential per hour, however often a refused player retries.
	ownerRevalidationNoticeInterval = time.Hour
	maxRevalidationNotices          = 10_000
)

type devicePairingState struct {
	gatewayPeers     *gatewaypeer.Set
	approvePrincipal *principalRateLimiter
	approveAddress   *principalRateLimiter
	initiateAddress  *principalRateLimiter

	mu      sync.Mutex
	notices map[string]time.Time
}

func newDevicePairingState(gatewayPeers *gatewaypeer.Set) devicePairingState {
	return devicePairingState{gatewayPeers: gatewayPeers,
		approvePrincipal: newPrincipalRateLimiter(quickConnectApproveBurst, devicePairingRefill, maxDevicePairingRateKeys),
		approveAddress:   newPrincipalRateLimiter(quickConnectApproveAddressBurst, devicePairingRefill, maxDevicePairingRateKeys),
		initiateAddress:  newPrincipalRateLimiter(quickConnectInitiateBurst, devicePairingRefill, maxDevicePairingRateKeys),
		notices:          map[string]time.Time{}}
}

// notice reports whether key's audit notice is due, at most once per interval.
func (state *devicePairingState) notice(key string, now time.Time) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.notices == nil {
		state.notices = map[string]time.Time{}
	}
	if last, seen := state.notices[key]; seen && now.Sub(last) < ownerRevalidationNoticeInterval {
		return false
	}
	if len(state.notices) >= maxRevalidationNotices {
		for stale, at := range state.notices {
			if now.Sub(at) >= ownerRevalidationNoticeInterval {
				delete(state.notices, stale)
			}
		}
		if len(state.notices) >= maxRevalidationNotices {
			clear(state.notices)
		}
	}
	state.notices[key] = now
	return true
}

func (handler *Handler) deviceOwner(principal Principal) devicecredential.Owner {
	return devicecredential.Owner{Issuer: principal.Issuer, Subject: principal.Subject, AccountID: PrincipalIdentityDigest(principal)}
}

func writeRetryAfter(response http.ResponseWriter, retryAfter time.Duration) {
	response.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
}

// createDevicePairingCode makes a one-time pairing code for the signed-in
// account (Settings → Devices → Pair a device). The code is answered once.
func (handler *Handler) createDevicePairingCode(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.deviceCredentialManager(response, request)
	if !ok {
		return
	}
	if allowed, retryAfter := handler.deviceCredentialLimiter.allow(PrincipalAdmissionKey(principal), time.Now()); !allowed {
		writeRetryAfter(response, retryAfter)
		writeAPIError(response, request, http.StatusTooManyRequests, "device_credential_rate_limited",
			"Too many media player credentials were created; retry later.")
		return
	}
	code, err := handler.deviceCredentials.CreatePairingCode(request.Context(), handler.deviceOwner(principal))
	switch {
	case errors.Is(err, devicecredential.ErrPairingsBusy):
		writeAPIError(response, request, http.StatusConflict, "device_pairing_limit",
			"This account already has several unused pairing codes; use one or wait for them to expire.")
		return
	case err != nil:
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are unavailable.")
		return
	}
	handler.recordAuthorizationAuditTarget(request, principal, "device_pairing.create", "succeeded", "pairing="+code.PairingID)
	writeJSON(response, http.StatusCreated, map[string]any{"code": code.Code, "expiresAt": code.ExpiresAt.UTC()})
}

// approveQuickConnect approves the pending QuickConnect pairing whose code a
// player shows, for the signed-in OIDC user (Settings → Devices → Approve a
// TV code). Budgeted per user and per client address.
func (handler *Handler) approveQuickConnect(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.deviceCredentialManager(response, request)
	if !ok {
		return
	}
	now := time.Now()
	state := &handler.devicePairing
	if allowed, retryAfter := state.approvePrincipal.allow(PrincipalAdmissionKey(principal), now); !allowed {
		handler.refuseQuickConnectApproval(response, request, principal, "principal", retryAfter)
		return
	}
	if !state.gatewayPeers.Contains(request.RemoteAddr) {
		if allowed, retryAfter := state.approveAddress.allow(anonymousAuditClientID(request.RemoteAddr), now); !allowed {
			state.approvePrincipal.refund(PrincipalAdmissionKey(principal))
			handler.refuseQuickConnectApproval(response, request, principal, "client_address", retryAfter)
			return
		}
	}
	var input struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(response, request, &input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_device_credential_request",
			"The media player credential request is invalid.")
		return
	}
	pairing, err := handler.deviceCredentials.ApproveQuickConnect(request.Context(), handler.deviceOwner(principal), input.Code)
	switch {
	case errors.Is(err, devicecredential.ErrPairingNotFound):
		handler.recordAuthorizationAudit(request, principal, "device_pairing.approve", "not_found")
		writeAPIError(response, request, http.StatusNotFound, "quick_connect_code_not_found",
			"No device is waiting with this code. Check the code on the device, or start again there.")
		return
	case err != nil:
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are unavailable.")
		return
	}
	handler.recordAuthorizationAuditTarget(request, principal, "device_pairing.approve", "succeeded", "pairing="+pairing.ID)
	writeJSON(response, http.StatusOK, map[string]any{"clientName": pairing.ClientName, "deviceName": pairing.DeviceName})
}

func (handler *Handler) refuseQuickConnectApproval(response http.ResponseWriter, request *http.Request, principal Principal,
	budget string, retryAfter time.Duration) {
	if handler.devicePairing.notice("approve\x00"+budget+"\x00"+PrincipalAdmissionKey(principal), time.Now()) {
		handler.recordAuthorizationAuditTarget(request, principal, "device_pairing.approve", "rate_limited", "budget:"+budget)
	}
	writeRetryAfter(response, retryAfter)
	writeAPIError(response, request, http.StatusTooManyRequests, "quick_connect_rate_limited",
		"Too many codes were entered; retry later.")
}

// revokeAllDeviceCredentials signs every media player of the signed-in
// account out (Settings → Devices → Sign out everywhere).
func (handler *Handler) revokeAllDeviceCredentials(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.deviceCredentialManager(response, request)
	if !ok {
		return
	}
	account := PrincipalIdentityDigest(principal)
	revoked, err := handler.deviceCredentials.RevokeAccount(request.Context(), account, devicecredential.ReasonOwner)
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are unavailable.")
		return
	}
	handler.recordAuthorizationAuditTarget(request, principal, "device_credential.revoke_all", "succeeded",
		fmt.Sprintf("revoked=%d", revoked))
	writeJSON(response, http.StatusOK, map[string]any{"revoked": revoked})
}

type adminDeviceCredentialView struct {
	deviceCredentialView
	AccountID string `json:"accountId"`
}

// listAllDeviceCredentials lists every account's media players, for
// administrators (Administration → Media players).
func (handler *Handler) listAllDeviceCredentials(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	if handler.deviceCredentials == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are not configured on this server.")
		return
	}
	credentials, err := handler.deviceCredentials.ListAll(request.Context())
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are unavailable.")
		return
	}
	items := make([]adminDeviceCredentialView, 0, len(credentials))
	for _, credential := range credentials {
		items = append(items, adminDeviceCredentialView{deviceCredentialView: deviceCredentialResponse(credential),
			AccountID: credential.AccountID})
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

// adminRevokeDeviceCredential revokes one media player of any account, for
// administrators. It takes effect on the player's next request.
func (handler *Handler) adminRevokeDeviceCredential(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	principal, ok := handler.requireAuthorization(response, request, CommandAdmin)
	if !ok {
		return
	}
	if handler.deviceCredentials == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are not configured on this server.")
		return
	}
	account, revoked, err := handler.deviceCredentials.RevokeAny(request.Context(), request.PathValue("credentialId"))
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "device_credentials_unavailable",
			"Media player credentials are unavailable.")
		return
	}
	if !revoked {
		writeAPIError(response, request, http.StatusNotFound, "device_credential_not_found",
			"The media player credential was not found.")
		return
	}
	handler.recordAuthorizationAuditTarget(request, principal, "device_credential.admin_revoke", "succeeded",
		fmt.Sprintf("credential=%s account=%s", request.PathValue("credentialId"), account))
	response.WriteHeader(http.StatusNoContent)
}

// Errors of the protocol-host functions below. A protocol host answers each
// with its protocol's own refusal.
var (
	// ErrQuickConnectRateLimited reports too many QuickConnect starts from
	// one player address.
	ErrQuickConnectRateLimited = errors.New("too many quick connect pairings from this address")
	// ErrDevicePairingRefused is every refused redemption or status check.
	ErrDevicePairingRefused = errors.New("device pairing refused")
)

// Pairing redemption routes a protocol host names.
const (
	RedeemPairingCodeVia  = "code"
	RedeemQuickConnectVia = "quick-connect"
)

// authenticateDeviceToken turns a paired player's token into the owner's
// user device principal: the credential lookup a protocol host calls for
// each request it does not serve publicly. A refused token is
// ErrUnauthenticated (errDeviceCredentialUnusable for one that exists but
// cannot be used now); a store outage is errDeviceCredentialsUnavailable. A
// token refused because its owner has not signed in within the revalidation
// window is audited, once per credential per hour.
func (handler *Handler) authenticateDeviceToken(request *http.Request, token string) (Principal, error) {
	if handler.deviceCredentials == nil {
		return Principal{}, errDeviceCredentialsUnavailable
	}
	result, err := handler.deviceCredentials.AuthenticateToken(request.Context(), token)
	var rejection *devicecredential.Rejection
	if errors.As(err, &rejection) {
		handler.noticeUnusableDeviceCredential(request, rejection)
		if rejection.Unusable {
			return Principal{}, errDeviceCredentialUnusable
		}
		return Principal{}, ErrUnauthenticated
	}
	if err != nil {
		slog.Error("verify device token", "error_code", "device_credential_store_failed")
		return Principal{}, errDeviceCredentialsUnavailable
	}
	return userDevicePrincipal(result), nil
}

func userDevicePrincipal(result devicecredential.Authenticated) Principal {
	return Principal{Kind: PrincipalUserDevice, Issuer: result.Owner.Issuer, Subject: result.Owner.Subject,
		Roles: []string{string(RoleUser)}, Scopes: []string{"catalog:read"}, CredentialID: result.Credential.ID}
}

// noticeUnusableDeviceCredential audits a credential refused because its
// owner was not seen within the revalidation window (Core cannot see the
// identity provider for a player that never presents an OIDC token), or
// because its sealed owner no longer opens.
func (handler *Handler) noticeUnusableDeviceCredential(request *http.Request, rejection *devicecredential.Rejection) {
	if rejection.CredentialID == "" ||
		rejection.Reason != devicecredential.UnusableOwnerStale && rejection.Reason != devicecredential.UnusableSeal {
		return
	}
	if !handler.devicePairing.notice("revalidate\x00"+rejection.CredentialID, time.Now()) {
		return
	}
	handler.recordAuthorizationAuditTarget(request, Principal{}, "device_credential.revalidate", "failed",
		fmt.Sprintf("credential=%s reason=%s", rejection.CredentialID, rejection.Reason))
}

// initiateQuickConnect starts a QuickConnect pairing for a player at source
// (its address as the protocol host saw it), budgeted per address.
func (handler *Handler) initiateQuickConnect(request *http.Request, source string,
	client devicecredential.Client) (devicecredential.QuickConnect, error) {
	if handler.deviceCredentials == nil {
		return devicecredential.QuickConnect{}, errDeviceCredentialsUnavailable
	}
	if allowed, _ := handler.devicePairing.initiateAddress.allow(sourceBudgetKey(source), time.Now()); !allowed {
		return devicecredential.QuickConnect{}, ErrQuickConnectRateLimited
	}
	started, err := handler.deviceCredentials.InitiateQuickConnect(request.Context(), client)
	if errors.Is(err, devicecredential.ErrPairingsBusy) {
		return devicecredential.QuickConnect{}, ErrQuickConnectRateLimited
	}
	return started, err
}

// quickConnectStatus reports whether the QuickConnect pairing polled with
// secret was approved; ErrDevicePairingRefused when there is no such live
// pairing.
func (handler *Handler) quickConnectStatus(request *http.Request, secret string) (bool, error) {
	if handler.deviceCredentials == nil {
		return false, errDeviceCredentialsUnavailable
	}
	approved, err := handler.deviceCredentials.QuickConnectStatus(request.Context(), secret)
	if errors.Is(err, devicecredential.ErrPairingNotFound) {
		return false, ErrDevicePairingRefused
	}
	return approved, err
}

// redeemDevicePairing redeems a pairing code (via code, value the code) or an
// approved QuickConnect pairing (via quick-connect, value its secret) for a
// player at source, and returns the token to answer once. Audited as
// device_pairing.redeem with the new credential, or as refused.
func (handler *Handler) redeemDevicePairing(request *http.Request, via, value, source string,
	client devicecredential.Client) (devicecredential.IssuedToken, error) {
	if handler.deviceCredentials == nil {
		return devicecredential.IssuedToken{}, errDeviceCredentialsUnavailable
	}
	var issued devicecredential.IssuedToken
	var err error
	switch via {
	case RedeemPairingCodeVia:
		issued, err = handler.deviceCredentials.RedeemPairingCode(request.Context(), value, source, client)
	case RedeemQuickConnectVia:
		issued, err = handler.deviceCredentials.RedeemQuickConnect(request.Context(), value, client)
	default:
		return devicecredential.IssuedToken{}, ErrDevicePairingRefused
	}
	var rejection *devicecredential.Rejection
	switch {
	case errors.As(err, &rejection):
		for _, burst := range rejection.Bursts {
			handler.recordAuthorizationAuditTarget(request, Principal{}, "device_pairing.redeem", "failure_burst",
				fmt.Sprintf("scope=%s key=%s failures=%d", burst.Scope, burst.Key, burst.Failures))
		}
		if rejection.RetryAfter > 0 {
			return devicecredential.IssuedToken{}, &deviceCredentialFailure{status: http.StatusTooManyRequests,
				code: "device_credential_throttled", message: "Too many failed sign-in attempts; retry later.",
				retryAfter: rejection.RetryAfter}
		}
		return devicecredential.IssuedToken{}, ErrDevicePairingRefused
	case errors.Is(err, devicecredential.ErrLimit):
		return devicecredential.IssuedToken{}, devicecredential.ErrLimit
	case err != nil:
		slog.Error("redeem device pairing", "error_code", "device_credential_store_failed")
		return devicecredential.IssuedToken{}, errDeviceCredentialsUnavailable
	}
	principal := userDevicePrincipal(devicecredential.Authenticated{Owner: issued.Owner, Credential: issued.Credential})
	handler.recordAuthorizationAuditTarget(request, principal, "device_pairing.redeem", "succeeded",
		fmt.Sprintf("pairing=%s credential=%s via=%s", issued.PairingID, issued.Credential.ID, via))
	return issued, nil
}

// revokeCallingDeviceCredential revokes the credential a user device
// principal presented (a player signing out).
func (handler *Handler) revokeCallingDeviceCredential(request *http.Request, principal Principal) error {
	if principal.Kind != PrincipalUserDevice || principal.CredentialID == "" {
		return ErrForbidden
	}
	if handler.deviceCredentials == nil {
		return errDeviceCredentialsUnavailable
	}
	revoked, err := handler.deviceCredentials.Revoke(request.Context(), PrincipalIdentityDigest(principal), principal.CredentialID)
	if err != nil {
		return errDeviceCredentialsUnavailable
	}
	if revoked {
		handler.recordAuthorizationAuditTarget(request, principal, "device_credential.revoke", "succeeded",
			"credential="+principal.CredentialID+" by=device")
	}
	return nil
}

// sourceBudgetKey buckets a player address as the per-source budgets do: an
// address, or an IPv6 address's /64.
func sourceBudgetKey(source string) string {
	source = strings.TrimSpace(source)
	if address, err := netip.ParseAddr(source); err == nil {
		if address = address.Unmap(); address.Is6() {
			prefix, _ := address.Prefix(64)
			return prefix.String()
		}
		return address.String()
	}
	if prefix, err := netip.ParsePrefix(source); err == nil {
		return prefix.Masked().String()
	}
	return anonymousAuditClientID(source)
}

// devicePrincipalMayDownload applies the owner's effective client policy to a
// player's original download: media:download only when downloads and
// original media are allowed for the owner, for the requested library.
func (handler *Handler) devicePrincipalMayDownload(request *http.Request, principal Principal) bool {
	if handler.clientPolicies == nil {
		return false
	}
	policy, err := handler.resolveClientPolicy(request, principal, requestLibraryID(request.URL.Path), "protocol")
	return err == nil && devicePolicyAllowsDownloads(policy)
}

func devicePolicyAllowsDownloads(policy storage.EffectiveClientPolicy) bool {
	return policy.Rules.DownloadsAllowed && policy.Rules.OriginalMediaAllowed
}
