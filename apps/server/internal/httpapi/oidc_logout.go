package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// OpenID Connect Back-Channel Logout 1.0 logout tokens, verified by Core itself
// before the protocol service may revoke an account's media player credentials.
// The Web gateway relays the raw token; Core trusts
// nothing it says about the account.
const (
	backchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"
	// logoutTokenMaxAge is how old a logout token may be; ids are remembered
	// for this window plus the clock skew on both sides.
	logoutTokenMaxAge   = 10 * time.Minute
	logoutTokenSkew     = time.Minute
	maxLogoutTokenBytes = 8192
)

var errInvalidLogoutToken = errors.New("logout token is invalid")

// LogoutTokenClaims are the claims of a verified logout token Core acts on.
type LogoutTokenClaims struct {
	Issuer   string
	Subject  string
	TokenID  string
	IssuedAt time.Time
}

// ReplayUntil is when the token's id may be forgotten: after it, the token is
// too old to be accepted anyway.
func (claims LogoutTokenClaims) ReplayUntil() time.Time {
	return claims.IssuedAt.Add(logoutTokenMaxAge + 2*logoutTokenSkew)
}

// OIDCLogoutTokenVerifier verifies a back-channel logout token.
type OIDCLogoutTokenVerifier interface {
	VerifyLogoutToken(ctx context.Context, rawToken string) (LogoutTokenClaims, error)
}

type oidcLogoutTokenVerifier struct {
	verifier *oidc.IDTokenVerifier
	now      func() time.Time
}

// NewOIDCLogoutTokenVerifier verifies logout tokens from the configured issuer
// (the same provider, discovery and signing keys Core uses for access tokens)
// addressed to audience, the Web client's OIDC client id.
func NewOIDCLogoutTokenVerifier(ctx context.Context, issuer, audience string) (OIDCLogoutTokenVerifier, error) {
	issuer, audience = strings.TrimSpace(issuer), strings.TrimSpace(audience)
	if issuer == "" || audience == "" {
		return nil, fmt.Errorf("OIDC issuer and logout audience must not be empty")
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	// Logout tokens need not carry exp; freshness is checked on iat below.
	return &oidcLogoutTokenVerifier{now: time.Now,
		verifier: provider.Verifier(&oidc.Config{ClientID: audience, SkipExpiryCheck: true})}, nil
}

// VerifyLogoutToken checks the signature against the provider's keys, the
// issuer and audience, iat freshness, an expiry if present, the back-channel
// logout event, a subject (a sid-only token names no account), a token id, and
// the absence of nonce (which tells it from an ID token).
func (verifier *oidcLogoutTokenVerifier) VerifyLogoutToken(ctx context.Context, rawToken string) (LogoutTokenClaims, error) {
	if rawToken == "" || len(rawToken) > maxLogoutTokenBytes {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	token, err := verifier.verifier.Verify(ctx, rawToken)
	if err != nil {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	var raw map[string]json.RawMessage
	if err := token.Claims(&raw); err != nil {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	var claims struct {
		Subject string                     `json:"sub"`
		TokenID string                     `json:"jti"`
		Events  map[string]json.RawMessage `json:"events"`
	}
	if err := token.Claims(&claims); err != nil {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	event, hasEvent := claims.Events[backchannelLogoutEvent]
	var eventObject map[string]any
	if !hasEvent || json.Unmarshal(event, &eventObject) != nil || eventObject == nil {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	if _, hasNonce := raw["nonce"]; hasNonce {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	if strings.TrimSpace(claims.Subject) == "" || strings.TrimSpace(claims.TokenID) == "" || len(claims.TokenID) > 256 {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	now := verifier.now()
	if token.IssuedAt.IsZero() || token.IssuedAt.Before(now.Add(-logoutTokenMaxAge-logoutTokenSkew)) ||
		token.IssuedAt.After(now.Add(logoutTokenSkew)) {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	if !token.Expiry.IsZero() && token.Expiry.Before(now.Add(-logoutTokenSkew)) {
		return LogoutTokenClaims{}, errInvalidLogoutToken
	}
	return LogoutTokenClaims{Issuer: token.Issuer, Subject: claims.Subject, TokenID: claims.TokenID,
		IssuedAt: token.IssuedAt}, nil
}
