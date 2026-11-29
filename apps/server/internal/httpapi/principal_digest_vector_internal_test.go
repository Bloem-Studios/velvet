package httpapi

import "testing"

// The shared test vector for the acting-account contract. For an OIDC user
// with iss https://issuer.example and sub user-123:
//
//   - PrincipalIdentityDigest, the per-account bucket of a scene open and the
//     accountId Core reports (client policy, device credentials), is
//     sha256("oidc_user\x00https://issuer.example\x00user-123");
//   - principalAccount, the Web account pin (account-pin.js), is
//     sha256("oidc\x00https://issuer.example\x00user-123").
//
// They differ, so the gateway never names an account pin as the acting
// account: it asks Core (GET /api/v1/client-policy) for accountId.
func TestPrincipalDigestTestVector(t *testing.T) {
	user := Principal{Kind: PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "user-123"}
	const bucket = "45945dcbdc05a69435ad1835b8ca551c55b08cb238737a0025ace544537ce64e"
	const pin = "227465e29733a06dbc83b0791d239ef17f7ecb911932c0446c03006b5b3edb0a"
	if got := PrincipalIdentityDigest(user); got != bucket {
		t.Fatalf("PrincipalIdentityDigest = %s, want %s", got, bucket)
	}
	if got := principalAccount(user); got != pin {
		t.Fatalf("principalAccount = %s, want %s", got, pin)
	}
	// A player acting for the same owner has the owner's digest.
	device := Principal{Kind: PrincipalUserDevice, Issuer: user.Issuer, Subject: user.Subject}
	if got := PrincipalIdentityDigest(device); got != bucket {
		t.Fatalf("a player's digest = %s, want its owner's %s", got, bucket)
	}
}
