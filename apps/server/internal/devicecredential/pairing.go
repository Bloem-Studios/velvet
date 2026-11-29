package devicecredential

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Paired players (Jellyfin plan piece 2). A player is paired
// either with a one-time code the signed-in owner made (Settings → Devices →
// Pair a device) or by QuickConnect: the player starts a pairing and shows a
// short code, the signed-in owner approves that code, and the player redeems
// the approved pairing with its polling secret. Both end with the player
// holding a random token, answered once; Core stores only its keyed digest
// and the owner sealed under a key only the token derives, as for
// username-and-code credentials.
const (
	// PairingCodeLifetime is how long a pairing code can be redeemed.
	PairingCodeLifetime = 15 * time.Minute
	// QuickConnectLifetime is how long a QuickConnect pairing waits for
	// approval and redemption.
	QuickConnectLifetime = 10 * time.Minute
	// QuickConnectCodeLength is the digits a player shows. Jellyfin players
	// show QuickConnect codes as six digits.
	QuickConnectCodeLength = 6
	// TokenIdleLifetime is how long a paired token keeps working without use.
	TokenIdleLifetime = 90 * 24 * time.Hour
	// MaxLivePairingCodes bounds an account's unredeemed pairing codes.
	MaxLivePairingCodes = 5
	// MaxLiveQuickConnect bounds the environment's unredeemed QuickConnect
	// pairings, which no account owns until approval.
	MaxLiveQuickConnect = 1000

	tokenBytes          = 32
	quickConnectSecrets = 32
	maxClientName       = 100
	maxClientVersion    = 64
	maxDeviceID         = 100
	maxPairingAttempts  = 8
	pairingThrottleUser = "\x00pairing-code"
)

var (
	// ErrPairingNotFound is every refused pairing step: an unknown, expired,
	// already approved or already redeemed code or secret. Callers answer
	// with one error whatever the reason.
	ErrPairingNotFound = errors.New("device pairing was not found")
	// ErrPairingsBusy reports too many live pairings to start another.
	ErrPairingsBusy = storage.ErrDevicePairingLimit
)

// Client is what a player names itself when it pairs. Values are trimmed,
// stripped of control characters and cut to their limits; none is required.
type Client struct {
	ClientName    string
	ClientVersion string
	DeviceName    string
	DeviceID      string
}

// PairingCode is a new one-time pairing code. Code is grouped for typing and
// exists only in this value.
type PairingCode struct {
	PairingID string
	Code      string
	ExpiresAt time.Time
}

// QuickConnect is a new pending QuickConnect pairing: the code the player
// shows and the secret it polls and redeems with, each only in this value.
type QuickConnect struct {
	PairingID string
	Code      string
	Secret    string
	ExpiresAt time.Time
}

// IssuedToken is a credential issued to a paired player. Token exists only
// in this value; it is never stored or logged.
type IssuedToken struct {
	Owner      Owner
	Credential storage.DeviceCredential
	Token      string
	PairingID  string
}

// CreatePairingCode makes a one-time code for owner that a player redeems
// within PairingCodeLifetime.
func (service *Service) CreatePairingCode(ctx context.Context, owner Owner) (PairingCode, error) {
	if owner.Subject == "" || OwnerAccountID(owner.Issuer, owner.Subject) != owner.AccountID {
		return PairingCode{}, ErrInvalid
	}
	now := service.clock()
	for range maxPairingAttempts {
		id, err := newID()
		if err != nil {
			return PairingCode{}, fmt.Errorf("create pairing id: %w", err)
		}
		code, err := newCode()
		if err != nil {
			return PairingCode{}, fmt.Errorf("create pairing code: %w", err)
		}
		seal, err := service.sealPairingOwner(id, owner)
		if err != nil {
			return PairingCode{}, fmt.Errorf("seal pairing owner: %w", err)
		}
		pairing := storage.DevicePairing{ID: id, Environment: service.environment, Kind: storage.DevicePairingCodeKind,
			CodeDigest: service.digest(pairingCodeLabel, code), AccountID: owner.AccountID, OwnerSeal: seal,
			ExpiresAt: now.Add(PairingCodeLifetime)}
		err = service.store.CreateDevicePairing(ctx, pairing, MaxLivePairingCodes, now)
		if errors.Is(err, storage.ErrDevicePairingCodeTaken) {
			continue
		}
		if err != nil {
			return PairingCode{}, err
		}
		return PairingCode{PairingID: id, Code: FormatCode(code), ExpiresAt: pairing.ExpiresAt}, nil
	}
	return PairingCode{}, fmt.Errorf("create pairing code: no free code after %d attempts", maxPairingAttempts)
}

// RedeemPairingCode redeems a pairing code presented by a player at source
// and issues the player's token. Wrong codes spend the source's failure
// budget like wrong username-and-code guesses; every refusal is a
// *Rejection (errors.Is ErrRejected).
func (service *Service) RedeemPairingCode(ctx context.Context, code, source string, client Client) (IssuedToken, error) {
	now := service.clock()
	subject := throttleSubject{source: service.opaque("source", source), username: service.opaque("username", pairingThrottleUser)}
	blocked, scope, retryAfter := service.throttle.check(subject, now)
	if blocked && scope != ScopeUsername {
		return IssuedToken{}, &Rejection{RetryAfter: max(retryAfter, time.Second)}
	}
	reject := func() error {
		rejection := &Rejection{Bursts: service.throttle.fail(subject, now)}
		if blocked {
			rejection.RetryAfter = max(retryAfter, time.Second)
		}
		return rejection
	}
	normalized, ok := NormalizeCode(code)
	if !ok {
		return IssuedToken{}, reject()
	}
	pairing, found, err := service.store.LiveDevicePairingByCode(ctx, service.environment, storage.DevicePairingCodeKind,
		service.digest(pairingCodeLabel, normalized), now)
	if err != nil {
		return IssuedToken{}, err
	}
	if !found || pairing.State != storage.DevicePairingPending {
		return IssuedToken{}, reject()
	}
	return service.redeem(ctx, pairing, storage.DevicePairingPending, client, pairing.CreatedAt, now)
}

// InitiateQuickConnect starts a pending QuickConnect pairing for a player.
func (service *Service) InitiateQuickConnect(ctx context.Context, client Client) (QuickConnect, error) {
	now := service.clock()
	client = normalizeClient(client)
	for range maxPairingAttempts {
		id, err := newID()
		if err != nil {
			return QuickConnect{}, fmt.Errorf("create quick connect id: %w", err)
		}
		code, err := newDigits(QuickConnectCodeLength)
		if err != nil {
			return QuickConnect{}, fmt.Errorf("create quick connect code: %w", err)
		}
		secret, err := randomHex(quickConnectSecrets)
		if err != nil {
			return QuickConnect{}, fmt.Errorf("create quick connect secret: %w", err)
		}
		pairing := storage.DevicePairing{ID: id, Environment: service.environment, Kind: storage.DevicePairingQuickConnectKind,
			CodeDigest: service.digest(quickConnectCodeLabel, code), SecretDigest: service.digest(quickConnectSecretLabel, secret),
			ClientName: client.ClientName, ClientVersion: client.ClientVersion, DeviceName: client.DeviceName,
			DeviceID: client.DeviceID, ExpiresAt: now.Add(QuickConnectLifetime)}
		err = service.store.CreateDevicePairing(ctx, pairing, MaxLiveQuickConnect, now)
		if errors.Is(err, storage.ErrDevicePairingCodeTaken) {
			continue
		}
		if err != nil {
			return QuickConnect{}, err
		}
		return QuickConnect{PairingID: id, Code: code, Secret: secret, ExpiresAt: pairing.ExpiresAt}, nil
	}
	return QuickConnect{}, fmt.Errorf("create quick connect code: no free code after %d attempts", maxPairingAttempts)
}

// QuickConnectStatus reports whether the live QuickConnect pairing polled
// with secret has been approved. An unknown, lapsed or redeemed pairing is
// ErrPairingNotFound.
func (service *Service) QuickConnectStatus(ctx context.Context, secret string) (bool, error) {
	pairing, err := service.liveQuickConnect(ctx, secret)
	if err != nil {
		return false, err
	}
	return pairing.State == storage.DevicePairingApproved, nil
}

// ApproveQuickConnect approves the pending QuickConnect pairing showing code
// for owner, the signed-in OIDC user, and returns it. A code that names no
// pending pairing (unknown, lapsed, already approved) is ErrPairingNotFound.
func (service *Service) ApproveQuickConnect(ctx context.Context, owner Owner, code string) (storage.DevicePairing, error) {
	if owner.Subject == "" || OwnerAccountID(owner.Issuer, owner.Subject) != owner.AccountID {
		return storage.DevicePairing{}, ErrInvalid
	}
	normalized, ok := NormalizeQuickConnectCode(code)
	if !ok {
		return storage.DevicePairing{}, ErrPairingNotFound
	}
	now := service.clock()
	pairing, found, err := service.store.LiveDevicePairingByCode(ctx, service.environment, storage.DevicePairingQuickConnectKind,
		service.digest(quickConnectCodeLabel, normalized), now)
	if err != nil {
		return storage.DevicePairing{}, err
	}
	if !found || pairing.State != storage.DevicePairingPending {
		return storage.DevicePairing{}, ErrPairingNotFound
	}
	seal, err := service.sealPairingOwner(pairing.ID, owner)
	if err != nil {
		return storage.DevicePairing{}, fmt.Errorf("seal pairing owner: %w", err)
	}
	approved, err := service.store.ApproveDevicePairing(ctx, service.environment, pairing.ID, owner.AccountID, seal, now)
	if err != nil {
		return storage.DevicePairing{}, err
	}
	if !approved {
		return storage.DevicePairing{}, ErrPairingNotFound
	}
	pairing.State, pairing.AccountID, pairing.OwnerSeal, pairing.ApprovedAt = storage.DevicePairingApproved, owner.AccountID, seal, now
	return pairing, nil
}

// RedeemQuickConnect redeems the approved QuickConnect pairing polled with
// secret and issues the player's token. client overrides what the player
// named itself when it started the pairing, field by field. Every refusal
// is a *Rejection.
func (service *Service) RedeemQuickConnect(ctx context.Context, secret string, client Client) (IssuedToken, error) {
	pairing, err := service.liveQuickConnect(ctx, secret)
	if errors.Is(err, ErrPairingNotFound) {
		return IssuedToken{}, &Rejection{}
	}
	if err != nil {
		return IssuedToken{}, err
	}
	if pairing.State != storage.DevicePairingApproved {
		return IssuedToken{}, &Rejection{}
	}
	client = normalizeClient(client)
	stored := Client{ClientName: pairing.ClientName, ClientVersion: pairing.ClientVersion, DeviceName: pairing.DeviceName,
		DeviceID: pairing.DeviceID}
	for _, field := range []struct{ value, fallback *string }{{&client.ClientName, &stored.ClientName},
		{&client.ClientVersion, &stored.ClientVersion}, {&client.DeviceName, &stored.DeviceName}, {&client.DeviceID, &stored.DeviceID}} {
		if *field.value == "" {
			*field.value = *field.fallback
		}
	}
	return service.redeem(ctx, pairing, storage.DevicePairingApproved, client, pairing.ApprovedAt, service.clock())
}

func (service *Service) liveQuickConnect(ctx context.Context, secret string) (storage.DevicePairing, error) {
	secret = strings.ToLower(strings.TrimSpace(secret))
	if len(secret) != 2*quickConnectSecrets || !isLowerHex(secret) {
		return storage.DevicePairing{}, ErrPairingNotFound
	}
	digest := service.digest(quickConnectSecretLabel, secret)
	pairing, found, err := service.store.DevicePairingBySecret(ctx, service.environment, digest)
	if err != nil {
		return storage.DevicePairing{}, err
	}
	if !found || !hmac.Equal([]byte(pairing.SecretDigest), []byte(digest)) || !pairing.ExpiresAt.After(service.clock()) ||
		pairing.State != storage.DevicePairingPending && pairing.State != storage.DevicePairingApproved {
		return storage.DevicePairing{}, ErrPairingNotFound
	}
	return pairing, nil
}

// redeem opens the pairing's owner, issues a token credential for it and
// redeems the pairing in the same transaction. ownerSeenAt is when the owner
// was last seen for this pairing: when the owner made the code or approved
// the QuickConnect pairing.
func (service *Service) redeem(ctx context.Context, pairing storage.DevicePairing, from string, client Client,
	ownerSeenAt, now time.Time) (IssuedToken, error) {
	issuer, subject, err := openUnder(service.pairingSealKey(pairing.ID), pairing.ID, pairing.OwnerSeal)
	if err != nil || OwnerAccountID(issuer, subject) != pairing.AccountID {
		slog.Error("device pairing owner seal does not open", "pairing_id", pairing.ID)
		return IssuedToken{}, &Rejection{Unusable: true, Reason: UnusableSeal}
	}
	owner := Owner{Issuer: issuer, Subject: subject, AccountID: pairing.AccountID}
	client = normalizeClient(client)
	id, err := newID()
	if err != nil {
		return IssuedToken{}, fmt.Errorf("create device credential id: %w", err)
	}
	token, err := randomHex(tokenBytes)
	if err != nil {
		return IssuedToken{}, fmt.Errorf("create device token: %w", err)
	}
	seal, err := sealUnder(keyed(service.key, tokenSealLabel, token), id, issuer, subject)
	if err != nil {
		return IssuedToken{}, fmt.Errorf("seal device credential owner: %w", err)
	}
	if ownerSeenAt.IsZero() || ownerSeenAt.After(now) {
		ownerSeenAt = now
	}
	credential := storage.DeviceCredential{ID: id, Environment: service.environment, AccountID: owner.AccountID,
		CodeDigest: service.digest(tokenDigestLabel, token), OwnerSeal: seal, DeviceName: client.DeviceName,
		Purpose: storage.DeviceCredentialPurposeGeneral, SecretKind: storage.DeviceCredentialTokenSecret,
		ClientName: client.ClientName, ClientVersion: client.ClientVersion, DeviceID: client.DeviceID,
		CreatedAt: now, ExpiresAt: now.Add(TokenIdleLifetime), OwnerSeenAt: ownerSeenAt}
	err = service.store.RedeemDevicePairing(ctx, service.environment, pairing.ID, from, credential, MaxGeneralPerAccount, now)
	switch {
	case errors.Is(err, storage.ErrDevicePairingNotFound):
		// Redeemed or lapsed in the meantime: a real code, not a guess.
		return IssuedToken{}, &Rejection{Unusable: true, Reason: UnusableRetired}
	case err != nil:
		return IssuedToken{}, err
	}
	credential.Environment = normalizedEnvironment(service.environment)
	return IssuedToken{Owner: owner, Credential: credential, Token: token, PairingID: pairing.ID}, nil
}

// AuthenticateToken verifies a paired player's token and its owner: the
// credential lookup protocol hosts call for each request. Revoked, idle,
// owner-stale and unknown tokens are each a *Rejection (Unusable with a
// Reason for a known one); storage outages are other errors. Tokens are 256
// random bits, so lookups spend no guessing budget; protocol hosts rate
// limit their own routes.
func (service *Service) AuthenticateToken(ctx context.Context, token string) (Authenticated, error) {
	token = strings.ToLower(strings.TrimSpace(token))
	if len(token) != 2*tokenBytes || !isLowerHex(token) {
		return Authenticated{}, &Rejection{}
	}
	now := service.clock()
	digest := service.digest(tokenDigestLabel, token)
	credential, found, err := service.store.DeviceCredentialByDigest(ctx, service.environment, digest)
	if err != nil {
		return Authenticated{}, err
	}
	if !found || !hmac.Equal([]byte(credential.CodeDigest), []byte(digest)) ||
		credential.SecretKind != storage.DeviceCredentialTokenSecret {
		retired, err := service.store.DeviceCredentialRetired(ctx, service.environment, digest, now)
		if err != nil {
			return Authenticated{}, err
		}
		if retired {
			return Authenticated{}, &Rejection{Unusable: true, Reason: UnusableRetired}
		}
		return Authenticated{}, &Rejection{}
	}
	if reason := service.unusable(credential, now); reason != "" {
		return Authenticated{}, &Rejection{Unusable: true, Reason: reason, CredentialID: credential.ID}
	}
	issuer, subject, err := openUnder(keyed(service.key, tokenSealLabel, token), credential.ID, credential.OwnerSeal)
	if err != nil || OwnerAccountID(issuer, subject) != credential.AccountID {
		slog.Error("device credential owner seal does not open", "credential_id", credential.ID)
		return Authenticated{}, &Rejection{Unusable: true, Reason: UnusableSeal, CredentialID: credential.ID}
	}
	service.recordUse(ctx, &credential, now)
	return Authenticated{Owner: Owner{Issuer: issuer, Subject: subject, AccountID: credential.AccountID},
		Credential: credential}, nil
}

// NormalizeQuickConnectCode drops the spaces and dashes people type and
// reports false for anything that is not a QuickConnect code.
func NormalizeQuickConnectCode(value string) (string, bool) {
	var builder strings.Builder
	for _, character := range value {
		switch {
		case character == ' ' || character == '-' || character == '\t':
			continue
		case character >= '0' && character <= '9':
			builder.WriteRune(character)
		default:
			return "", false
		}
		if builder.Len() > QuickConnectCodeLength {
			return "", false
		}
	}
	code := builder.String()
	return code, len(code) == QuickConnectCodeLength
}

func (service *Service) digest(label, value string) string {
	return hex.EncodeToString(keyed(service.key, label, value))
}

func (service *Service) pairingSealKey(id string) []byte {
	return keyed(service.key, pairingSealLabel, id)
}

// sealPairingOwner seals the owner on a pairing row for the few minutes
// until the player redeems it: under a key derived from the server key and
// the pairing id, so a database copy alone cannot read it.
func (service *Service) sealPairingOwner(id string, owner Owner) (string, error) {
	return sealUnder(service.pairingSealKey(id), id, owner.Issuer, owner.Subject)
}

func normalizeClient(client Client) Client {
	client = Client{ClientName: clientField(client.ClientName, maxClientName),
		ClientVersion: clientField(client.ClientVersion, maxClientVersion),
		DeviceName:    clientField(client.DeviceName, MaxDeviceNameLength), DeviceID: clientField(client.DeviceID, maxDeviceID)}
	return client
}

// clientField keeps printable characters, trimmed, cut to limit characters.
func clientField(value string, limit int) string {
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	var builder strings.Builder
	count := 0
	for _, character := range strings.TrimSpace(value) {
		if unicode.IsControl(character) {
			continue
		}
		if count == limit {
			break
		}
		builder.WriteRune(character)
		count++
	}
	return strings.TrimSpace(builder.String())
}

func newDigits(length int) (string, error) {
	var builder strings.Builder
	limit := big.NewInt(10)
	for range length {
		digit, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		builder.WriteByte(byte('0' + digit.Int64()))
	}
	return builder.String(), nil
}

func randomHex(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func isLowerHex(value string) bool {
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}
