package httpapi

import (
	"net/http"
	"regexp"
)

// The acting-account contract (the nominal-frame-rate probe uses the same one).
//
// The Web gateway reads the catalog for players (DeoVR, Jellyfin) with its
// own service credentials, so a per-account limit would see one shared
// caller. On a read made for a player, the gateway names the player's owner
// in one Velvet-Acting-Account value: the owner's principal digest, exactly
// as Core reports it in accountId from GET
// /api/v1/account/device-credentials/current (64 lowercase hex characters),
// sent unchanged. Core honours it only from the gateway's service
// credentials: device-token principals with subject protocol-service (the
// protocol service token) or bootstrap-device (the bootstrap device token).
// From any other caller, as more than one value, or as any other value, it is
// ignored. A caller that needs a namespaced key (such as the acting: probe
// share key) builds it from the returned digest itself.

// ActingAccountHeader is the request header naming the player owner a
// gateway read is made for.
const ActingAccountHeader = "Velvet-Acting-Account"

// actingAccountPattern is a principal digest: 64 lowercase hex characters.
var actingAccountPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// gatewayServicePrincipal reports whether principal is one of the Web
// gateway's service credentials, the only callers that may name an acting
// account.
func gatewayServicePrincipal(principal Principal) bool {
	return principal.Kind == PrincipalDeviceToken &&
		(principal.Subject == ProtocolServiceSubject || principal.Subject == BootstrapDeviceSubject)
}

// trustedActingAccount returns the acting account the request names when it
// comes from the gateway's service credentials with exactly one well-formed
// Velvet-Acting-Account value.
func trustedActingAccount(request *http.Request, principal Principal) (string, bool) {
	if !gatewayServicePrincipal(principal) {
		return "", false
	}
	values := request.Header.Values(ActingAccountHeader)
	if len(values) != 1 || !actingAccountPattern.MatchString(values[0]) {
		return "", false
	}
	return values[0], true
}

// actingAccountDigest is the account a request acts for: the player owner a
// gateway read names under the acting-account contract, otherwise the
// caller's own principal digest ("anonymous" without a principal).
func actingAccountDigest(request *http.Request) string {
	principal, ok := request.Context().Value(principalContextKey{}).(Principal)
	if !ok {
		return "anonymous"
	}
	if acting, ok := trustedActingAccount(request, principal); ok {
		return acting
	}
	return PrincipalIdentityDigest(principal)
}
