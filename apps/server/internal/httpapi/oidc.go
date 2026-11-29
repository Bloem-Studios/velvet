package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

type oidcAccessTokenVerifier struct {
	verifier *oidc.IDTokenVerifier
	clientID string
}

// OIDCProviderConfig is an operator-approved issuer and audience pair.
// Subjects are qualified by the verified issuer for user-data operations.
type OIDCProviderConfig struct {
	Issuer   string
	ClientID string
}

type oidcAccessTokenVerifiers []OIDCAccessTokenVerifier

func NewOIDCAccessTokenVerifier(ctx context.Context, issuer, clientID string, additional ...OIDCProviderConfig) (OIDCAccessTokenVerifier, error) {
	providers := append([]OIDCProviderConfig{{Issuer: issuer, ClientID: clientID}}, additional...)
	verifiers := make(oidcAccessTokenVerifiers, 0, len(providers))
	for _, configured := range providers {
		if strings.TrimSpace(configured.Issuer) == "" || strings.TrimSpace(configured.ClientID) == "" {
			return nil, fmt.Errorf("OIDC issuer and client ID must not be empty")
		}
		provider, err := oidc.NewProvider(ctx, strings.TrimSpace(configured.Issuer))
		if err != nil {
			return nil, fmt.Errorf("discover OIDC provider: %w", err)
		}
		clientID := strings.TrimSpace(configured.ClientID)
		verifiers = append(verifiers, &oidcAccessTokenVerifier{clientID: clientID, verifier: provider.Verifier(&oidc.Config{
			ClientID: clientID,
		})})
	}
	return verifiers, nil
}

func (verifiers oidcAccessTokenVerifiers) VerifyAccessToken(ctx context.Context, rawToken string) (OIDCIdentityClaims, error) {
	// Only preconfigured providers are consulted. Token claims never select a discovery URL.
	for _, verifier := range verifiers {
		if claims, err := verifier.VerifyAccessToken(ctx, rawToken); err == nil {
			return claims, nil
		}
	}
	return OIDCIdentityClaims{}, ErrUnauthenticated
}

func (verifier *oidcAccessTokenVerifier) VerifyAccessToken(ctx context.Context, rawToken string) (OIDCIdentityClaims, error) {
	token, err := verifier.verifier.Verify(ctx, rawToken)
	if err != nil {
		return OIDCIdentityClaims{}, fmt.Errorf("verify OIDC token: %w", err)
	}
	var claims struct {
		Subject         string   `json:"sub"`
		Scope           string   `json:"scope"`
		Scopes          []string `json:"scp"`
		Roles           []string `json:"roles"`
		AuthorizedParty string   `json:"azp"`
		RealmAccess     struct {
			Roles []string `json:"roles"`
		} `json:"realm_access"`
	}
	if err := token.Claims(&claims); err != nil {
		return OIDCIdentityClaims{}, fmt.Errorf("decode OIDC claims: %w", err)
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return OIDCIdentityClaims{}, ErrUnauthenticated
	}
	if strings.TrimSpace(claims.AuthorizedParty) != "" && claims.AuthorizedParty != verifier.clientID {
		return OIDCIdentityClaims{}, ErrUnauthenticated
	}
	// Bearer tokens must be access tokens, not ID tokens. Acceptance requires positive
	// access-token evidence: a JOSE header typed at+jwt, or an OAuth scope (scope/scp).
	// OIDC ID tokens never define a scope. Authentik access tokens keep the
	// authorization-request nonce and add scope, so nonce alone cannot reject them, and a
	// markerless token with neither typing nor a scope is not an access token either.
	tokenType, typed := joseTokenType(rawToken)
	accessTokenEvidence := (typed && isAccessTokenType(tokenType)) ||
		strings.TrimSpace(claims.Scope) != "" || len(claims.Scopes) > 0
	if !accessTokenEvidence {
		return OIDCIdentityClaims{}, ErrUnauthenticated
	}
	return OIDCIdentityClaims{
		Issuer:  token.Issuer,
		Subject: claims.Subject,
		Scopes:  uniqueValues(append(strings.Fields(claims.Scope), claims.Scopes...)),
		Roles:   normalizeOIDCRoles(append(claims.Roles, claims.RealmAccess.Roles...)),
	}, nil
}

func joseTokenType(rawToken string) (string, bool) {
	header, _, found := strings.Cut(rawToken, ".")
	if !found || len(header) > 4096 {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(header)
	if err != nil {
		return "", false
	}
	var fields struct {
		Type string `json:"typ"`
	}
	if json.Unmarshal(decoded, &fields) != nil || strings.TrimSpace(fields.Type) == "" {
		return "", false
	}
	return strings.TrimSpace(fields.Type), true
}

func isAccessTokenType(tokenType string) bool {
	tokenType = strings.ToLower(strings.TrimSpace(tokenType))
	return tokenType == "at+jwt" || tokenType == "application/at+jwt"
}

func normalizeOIDCRoles(values []string) []string {
	roles := uniqueValues(values)
	if containsValue(roles, string(RoleAdmin)) {
		return []string{string(RoleAdmin)}
	}
	if containsValue(roles, string(RoleUser)) {
		return []string{string(RoleUser)}
	}
	return nil
}

func uniqueValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
