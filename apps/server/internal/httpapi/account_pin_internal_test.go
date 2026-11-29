package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// The account Core names a verified access token by comes from the token's own iss and sub
// bytes, exactly as the web gateway reads them from the same token: the verifier
// neither trims nor normalizes them.
func TestVerifiedAccessTokenNamesTheAccountOfItsOwnClaims(t *testing.T) {
	key := newOIDCTestKey(t, "pin")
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
			_ = json.NewEncoder(response).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{publicOIDCTestKey(key)}})
		default:
			http.NotFound(response, request)
		}
	}))
	t.Cleanup(issuer.Close)
	verifier, err := NewOIDCAccessTokenVerifier(context.Background(), issuer.URL, "velvet-client")
	if err != nil {
		t.Fatalf("create verifier: %v", err)
	}
	for _, subject := range []string{"alice", " zoë-🦊 ", "a\tb"} {
		token := signedOIDCTestTokenWithClaims(t, key, issuer.URL, "velvet-client", time.Now().Add(time.Minute),
			"at+jwt", map[string]any{"sub": subject, "azp": "velvet-client"})
		claims, err := verifier.VerifyAccessToken(context.Background(), token)
		if err != nil {
			t.Fatalf("verify %q: %v", subject, err)
		}
		// What the gateway hashes: the token payload's iss and sub, as sent.
		payload, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
		if err != nil {
			t.Fatal(err)
		}
		var raw struct {
			Issuer  string `json:"iss"`
			Subject string `json:"sub"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil || raw.Subject != subject {
			t.Fatalf("token payload for %q: %v %#v", subject, err, raw)
		}
		sum := sha256.Sum256([]byte("oidc\x00" + raw.Issuer + "\x00" + raw.Subject))
		got := principalAccount(Principal{Kind: PrincipalOIDCUser, Issuer: claims.Issuer, Subject: claims.Subject})
		if got != hex.EncodeToString(sum[:]) {
			t.Fatalf("%q: Core names %s, the token's claims name %s", subject, got, hex.EncodeToString(sum[:]))
		}
	}
}
