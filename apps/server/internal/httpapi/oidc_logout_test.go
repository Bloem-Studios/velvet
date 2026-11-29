package httpapi_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

const (
	logoutAudience = "velvet-web"
	logoutEvent    = "http://schemas.openid.net/event/backchannel-logout"
)

// testIdentityProvider serves OIDC discovery and a JWKS for one RSA key, and
// signs tokens with it, as an identity provider's back-channel logout would.
type testIdentityProvider struct {
	issuer string
	key    *rsa.PrivateKey
}

func newTestIdentityProvider(t *testing.T) *testIdentityProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	provider := &testIdentityProvider{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(response http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(response).Encode(map[string]any{"issuer": provider.issuer, "jwks_uri": provider.issuer + "/jwks",
			"authorization_endpoint": provider.issuer + "/authorize", "token_endpoint": provider.issuer + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/jwks", func(response http.ResponseWriter, _ *http.Request) {
		encode := func(value []byte) string { return base64.RawURLEncoding.EncodeToString(value) }
		_ = json.NewEncoder(response).Encode(map[string]any{"keys": []map[string]any{{"kty": "RSA", "kid": "key-1",
			"use": "sig", "alg": "RS256", "n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes())}}})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	provider.issuer = server.URL
	return provider
}

// logoutClaims are valid back-channel logout claims for subject.
func (provider *testIdentityProvider) logoutClaims(subject, jti string) map[string]any {
	return map[string]any{"iss": provider.issuer, "aud": logoutAudience, "iat": time.Now().Unix(), "jti": jti,
		"sub": subject, "events": map[string]any{logoutEvent: map[string]any{}}}
}

func (provider *testIdentityProvider) sign(t *testing.T, claims map[string]any, key *rsa.PrivateKey) string {
	t.Helper()
	encode := func(value any) string {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(encoded)
	}
	input := encode(map[string]any{"alg": "RS256", "typ": "logout+jwt", "kid": "key-1"}) + "." + encode(claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (provider *testIdentityProvider) verifier(t *testing.T) httpapi.OIDCLogoutTokenVerifier {
	t.Helper()
	verifier, err := httpapi.NewOIDCLogoutTokenVerifier(context.Background(), provider.issuer, logoutAudience)
	if err != nil {
		t.Fatal(err)
	}
	return verifier
}

func TestCoreVerifiesBackChannelLogoutTokensItself(t *testing.T) {
	provider := newTestIdentityProvider(t)
	verifier := provider.verifier(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	valid := provider.logoutClaims("carol", "jti-valid")
	claims, err := verifier.VerifyLogoutToken(context.Background(), provider.sign(t, valid, provider.key))
	if err != nil || claims.Issuer != provider.issuer || claims.Subject != "carol" || claims.TokenID != "jti-valid" ||
		!claims.ReplayUntil().After(time.Now().Add(10*time.Minute)) {
		t.Fatalf("valid token = %+v, %v", claims, err)
	}
	mutate := func(change func(map[string]any)) map[string]any {
		copied := provider.logoutClaims("carol", "jti-other")
		change(copied)
		return copied
	}
	for name, token := range map[string]string{
		"empty":           "",
		"not a jwt":       "not-a-jwt",
		"bad signature":   provider.sign(t, valid, otherKey),
		"wrong issuer":    provider.sign(t, mutate(func(c map[string]any) { c["iss"] = "https://other.example" }), provider.key),
		"wrong audience":  provider.sign(t, mutate(func(c map[string]any) { c["aud"] = "another-client" }), provider.key),
		"stale":           provider.sign(t, mutate(func(c map[string]any) { c["iat"] = time.Now().Add(-20 * time.Minute).Unix() }), provider.key),
		"from the future": provider.sign(t, mutate(func(c map[string]any) { c["iat"] = time.Now().Add(10 * time.Minute).Unix() }), provider.key),
		"expired":         provider.sign(t, mutate(func(c map[string]any) { c["exp"] = time.Now().Add(-5 * time.Minute).Unix() }), provider.key),
		"no iat":          provider.sign(t, mutate(func(c map[string]any) { delete(c, "iat") }), provider.key),
		"no event":        provider.sign(t, mutate(func(c map[string]any) { delete(c, "events") }), provider.key),
		"event not an object": provider.sign(t, mutate(func(c map[string]any) {
			c["events"] = map[string]any{logoutEvent: "yes"}
		}), provider.key),
		"sid only": provider.sign(t, mutate(func(c map[string]any) {
			delete(c, "sub")
			c["sid"] = "op-session-7"
		}), provider.key),
		"nonce (an ID token)": provider.sign(t, mutate(func(c map[string]any) { c["nonce"] = "n" }), provider.key),
		"no jti":              provider.sign(t, mutate(func(c map[string]any) { delete(c, "jti") }), provider.key),
	} {
		if _, err := verifier.VerifyLogoutToken(context.Background(), token); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := verifier.VerifyLogoutToken(context.Background(), strings.Repeat("a", 9000)); err == nil {
		t.Fatal("an oversized token was accepted")
	}
}
