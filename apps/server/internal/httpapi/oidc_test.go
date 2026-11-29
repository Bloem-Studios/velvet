package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestOIDCAccessTokenVerifierUsesDiscoveryJWKSAndRotatedKeys(t *testing.T) {
	firstKey := newOIDCTestKey(t, "first")
	secondKey := newOIDCTestKey(t, "second")
	var keyLock sync.RWMutex
	keys := []jose.JSONWebKey{publicOIDCTestKey(firstKey)}
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(response).Encode(map[string]any{
				"issuer": issuer.URL, "jwks_uri": issuer.URL + "/keys",
				"authorization_endpoint":                issuer.URL + "/authorize",
				"token_endpoint":                        issuer.URL + "/token",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/keys":
			keyLock.RLock()
			defer keyLock.RUnlock()
			_ = json.NewEncoder(response).Encode(jose.JSONWebKeySet{Keys: keys})
		default:
			http.NotFound(response, request)
		}
	}))
	t.Cleanup(issuer.Close)

	verifier, err := NewOIDCAccessTokenVerifier(context.Background(), issuer.URL, "velvet-client")
	if err != nil {
		t.Fatalf("create production verifier: %v", err)
	}
	valid := signedOIDCTestToken(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute))
	claims, err := verifier.VerifyAccessToken(context.Background(), valid)
	if err != nil {
		t.Fatalf("verify signed token: %v", err)
	}
	if claims.Subject != "user-123" || !equalStrings(claims.Scopes, []string{"catalog:read", "profile"}) ||
		!equalStrings(claims.Roles, []string{"admin"}) {
		t.Fatalf("claims were not normalized: %#v", claims)
	}
	// ID tokens carry no OAuth scope claim.
	for name, token := range map[string]string{
		"nonce claim": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"id+jwt", map[string]any{"nonce": "browser-flow", "scope": nil, "scp": nil}),
		"wrong authorized party": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"at+jwt", map[string]any{"azp": "another-client"}),
		"id token hash claim": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"JWT", map[string]any{"azp": "velvet-client", "at_hash": "c2lnbmVkLWhhc2g", "scope": nil, "scp": nil}),
		"keycloak id token": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"JWT", map[string]any{"azp": "velvet-client", "typ": "ID", "scope": nil, "scp": nil}),
		// Authentik's ID token is its access-token payload without azp, uid and scope.
		"authentik id token": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"JWT", map[string]any{"nonce": "browser-flow", "acr": "goauthentik.io/providers/oauth2/default",
				"scope": nil, "scp": nil}),
		"markerless token without access-token evidence": signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"JWT", map[string]any{"azp": "velvet-client", "typ": "Bearer", "scope": nil, "scp": nil}),
	} {
		if _, err := verifier.VerifyAccessToken(context.Background(), token); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	accessToken := signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
		"application/at+jwt", map[string]any{"azp": "velvet-client"})
	if _, err := verifier.VerifyAccessToken(context.Background(), accessToken); err != nil {
		t.Fatalf("valid typed access token was rejected: %v", err)
	}
	keycloakAccessToken := signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
		"JWT", map[string]any{"azp": "velvet-client", "typ": "Bearer"})
	if _, err := verifier.VerifyAccessToken(context.Background(), keycloakAccessToken); err != nil {
		t.Fatalf("untyped access token with matching azp was rejected: %v", err)
	}
	// Authentik encodes its ID-token claims as the access token, adding azp, uid and scope and
	// keeping the authorization-request nonce (providers/oauth2/id_token.py to_access_token).
	authentikAccessToken := signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
		"JWT", map[string]any{"nonce": "browser-flow", "azp": "velvet-client", "uid": "3f9a1c",
			"acr": "goauthentik.io/providers/oauth2/default", "scope": "openid profile email offline_access",
			"scp": nil, "realm_access": nil, "roles": []string{"admin"}})
	authentikClaims, err := verifier.VerifyAccessToken(context.Background(), authentikAccessToken)
	if err != nil {
		t.Fatalf("Authentik access token was rejected: %v", err)
	}
	if !equalStrings(authentikClaims.Roles, []string{"admin"}) {
		t.Fatalf("Authentik roles were not read: %#v", authentikClaims.Roles)
	}
	authentikOtherClient := signedOIDCTestTokenWithClaims(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
		"JWT", map[string]any{"nonce": "browser-flow", "azp": "velvetios", "scope": "openid velvet"})
	if _, err := verifier.VerifyAccessToken(context.Background(), authentikOtherClient); err == nil {
		t.Fatal("Authentik access token issued to another client was accepted")
	}

	for name, token := range map[string]string{
		"wrong audience": signedOIDCTestToken(t, firstKey, issuer.URL, "another-client", time.Now().Add(time.Minute)),
		"expired":        signedOIDCTestToken(t, firstKey, issuer.URL, "velvet-client", time.Now().Add(-time.Minute)),
	} {
		if _, err := verifier.VerifyAccessToken(context.Background(), token); err == nil {
			t.Fatalf("%s token was accepted", name)
		}
	}

	keyLock.Lock()
	keys = []jose.JSONWebKey{publicOIDCTestKey(secondKey)}
	keyLock.Unlock()
	rotated := signedOIDCTestToken(t, secondKey, issuer.URL, "velvet-client", time.Now().Add(time.Minute))
	if _, err := verifier.VerifyAccessToken(context.Background(), rotated); err != nil {
		t.Fatalf("verify token after JWKS rotation: %v", err)
	}
}

func newOIDCTestKey(t *testing.T, keyID string) jose.JSONWebKey {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate OIDC test key: %v", err)
	}
	return jose.JSONWebKey{Key: privateKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig"}
}

func publicOIDCTestKey(key jose.JSONWebKey) jose.JSONWebKey {
	return jose.JSONWebKey{Key: &key.Key.(*rsa.PrivateKey).PublicKey, KeyID: key.KeyID, Algorithm: key.Algorithm, Use: key.Use}
}

func signedOIDCTestToken(t *testing.T, key jose.JSONWebKey, issuer, audience string, expiry time.Time) string {
	return signedOIDCTestTokenWithClaims(t, key, issuer, audience, expiry, "JWT", nil)
}

func signedOIDCTestTokenWithClaims(t *testing.T, key jose.JSONWebKey, issuer, audience string, expiry time.Time,
	tokenType string, extra map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType(jose.ContentType(tokenType)).WithHeader("kid", key.KeyID))
	if err != nil {
		t.Fatalf("create OIDC test signer: %v", err)
	}
	claims := map[string]any{"scope": "catalog:read profile", "scp": []string{"profile"},
		"roles": []string{"viewer"}, "realm_access": map[string]any{"roles": []string{"admin", "viewer"}}}
	for name, value := range extra {
		if value == nil {
			// A nil value removes a default claim, for example scope on an ID token.
			delete(claims, name)
			continue
		}
		claims[name] = value
	}
	serialized, err := jwt.Signed(signer).Claims(jwt.Claims{
		Issuer: issuer, Subject: "user-123", Audience: jwt.Audience{audience},
		Expiry: jwt.NewNumericDate(expiry), IssuedAt: jwt.NewNumericDate(time.Now().Add(-time.Second)),
	}).Claims(claims).Serialize()
	if err != nil {
		t.Fatalf("sign OIDC test token: %v", err)
	}
	return serialized
}

func equalStrings(actual, expected []string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for index := range actual {
		if actual[index] != expected[index] {
			return false
		}
	}
	return true
}

func TestOIDCAccessTokenVerifierRestrictsEachIssuerToItsClient(t *testing.T) {
	key := newOIDCTestKey(t, "shared-authentik-key")
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/keys" {
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{publicOIDCTestKey(key)}})
			return
		}
		for _, name := range []string{"web", "ios", "android"} {
			if r.URL.Path == "/"+name+"/.well-known/openid-configuration" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer": provider.URL + "/" + name, "jwks_uri": provider.URL + "/keys",
					"id_token_signing_alg_values_supported": []string{"RS256"},
				})
				return
			}
		}
		t.Errorf("unexpected discovery request: %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(provider.Close)
	verifier, err := NewOIDCAccessTokenVerifier(context.Background(), provider.URL+"/web", "web-client",
		OIDCProviderConfig{Issuer: provider.URL + "/ios", ClientID: "velvet-ios"},
		OIDCProviderConfig{Issuer: provider.URL + "/android", ClientID: "velvet-android"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, issuer, audience string
		expired, accepted      bool
	}{
		{"web", "/web", "web-client", false, true},
		{"ios", "/ios", "velvet-ios", false, true},
		{"android", "/android", "velvet-android", false, true},
		{"ios token with android audience", "/ios", "velvet-android", false, false},
		{"web token with ios audience", "/web", "velvet-ios", false, false},
		{"untrusted issuer", "/untrusted", "velvet-ios", false, false},
		{"wrong audience", "/ios", "other-client", false, false},
		{"expired mobile token", "/ios", "velvet-ios", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expiry := time.Now().Add(time.Minute)
			if tc.expired {
				expiry = time.Now().Add(-time.Minute)
			}
			token := signedOIDCTestToken(t, key, provider.URL+tc.issuer, tc.audience, expiry)
			claims, err := verifier.VerifyAccessToken(context.Background(), token)
			if (err == nil) != tc.accepted {
				t.Fatalf("accepted=%v error=%v", tc.accepted, err)
			}
			if tc.accepted && (claims.Subject != "user-123" || !equalStrings(claims.Roles, []string{"admin"})) {
				t.Fatalf("unexpected claims: %#v", claims)
			}
		})
	}
	badKey := newOIDCTestKey(t, "forged")
	forged := signedOIDCTestToken(t, badKey, provider.URL+"/ios", "velvet-ios", time.Now().Add(time.Minute))
	for _, token := range []string{"", "not-a-jwt", forged} {
		if _, err := verifier.VerifyAccessToken(context.Background(), token); err == nil {
			t.Fatal("invalid token accepted")
		}
	}
}
