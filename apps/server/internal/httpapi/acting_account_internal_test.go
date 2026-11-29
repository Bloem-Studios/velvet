package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

// actingDigestFor is actingAccountDigest for a request authenticated as
// principal carrying the given Velvet-Acting-Account values.
func actingDigestFor(principal Principal, values ...string) string {
	request := httptest.NewRequest("GET", "/api/v1/scenes/scene", nil)
	for _, value := range values {
		request.Header.Add(ActingAccountHeader, value)
	}
	request = request.WithContext(context.WithValue(request.Context(), principalContextKey{}, principal))
	return actingAccountDigest(request)
}

// The acting-account contract shared with the frame-rate probe: the gateway's service
// credentials name a player owner by Core's principal digest, in exactly one
// Velvet-Acting-Account value; anything else falls back to the caller's own
// digest.
func TestActingAccountDigestContract(t *testing.T) {
	owner, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	gateways := []Principal{
		{Kind: PrincipalDeviceToken, Subject: ProtocolServiceSubject},
		{Kind: PrincipalDeviceToken, Subject: BootstrapDeviceSubject},
	}
	for _, gateway := range gateways {
		own := PrincipalIdentityDigest(gateway)
		if got := actingDigestFor(gateway, owner); got != owner {
			t.Fatalf("%s naming %s = %q", gateway.Subject, owner, got)
		}
		for name, values := range map[string][]string{
			"none":           nil,
			"two values":     {owner, other},
			"the same twice": {owner, owner},
			"upper case":     {strings.Repeat("A", 64)},
			"too long":       {strings.Repeat("a", 65)},
			"too short":      {strings.Repeat("a", 63)},
			"a 32-hex id":    {strings.Repeat("a", 32)},
			"namespaced":     {"acting:" + owner},
			"padded":         {" " + owner},
		} {
			if got := actingDigestFor(gateway, values...); got != own {
				t.Fatalf("%s with %s = %q, want its own digest", gateway.Subject, name, got)
			}
		}
	}
	for _, caller := range []Principal{
		{Kind: PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "viewer"},
		{Kind: PrincipalUserDevice, Issuer: "https://issuer.example", Subject: "player-owner"},
		{Kind: PrincipalDeviceToken, Subject: "automation-service"},
	} {
		if got := actingDigestFor(caller, owner); got != PrincipalIdentityDigest(caller) {
			t.Fatalf("%s/%s naming an owner = %q, want its own digest", caller.Kind, caller.Subject, got)
		}
	}
}
