package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Device pairing kinds. A code pairing is made by the
// signed-in owner and redeemed by a player that presents its code; a
// QuickConnect pairing is started by a player, approved by the owner through
// its short code, and redeemed by the player with its polling secret.
const (
	DevicePairingCodeKind         = "code"
	DevicePairingQuickConnectKind = "quick_connect"
)

// Device pairing states. A code pairing is pending until it is redeemed; a
// QuickConnect pairing is pending until its owner approves it, then approved
// until the player redeems it. Expired marks a pairing that lapsed first, or
// that an account-wide revocation ended before it was redeemed.
const (
	DevicePairingPending  = "pending"
	DevicePairingApproved = "approved"
	DevicePairingRedeemed = "redeemed"
	DevicePairingExpired  = "expired"
)

// DevicePairingRetention is how long a finished or lapsed pairing row is kept
// before it is purged.
const DevicePairingRetention = 24 * time.Hour

var (
	ErrInvalidDevicePairing = errors.New("device pairing is invalid")
	// ErrDevicePairingCodeTaken reports that a live pairing already holds the
	// code; the caller draws another.
	ErrDevicePairingCodeTaken = errors.New("device pairing code is taken")
	// ErrDevicePairingLimit reports too many live pairings of the kind.
	ErrDevicePairingLimit = errors.New("too many live device pairings")
	// ErrDevicePairingNotFound reports that no live pairing in the expected
	// state matches (unknown, expired, already approved or redeemed).
	ErrDevicePairingNotFound = errors.New("device pairing was not found")
)

// DevicePairing is one pairing. It never holds a code or secret: CodeDigest
// and SecretDigest are keyed digests. AccountID and OwnerSeal are set at
// creation for a code pairing and on approval for a QuickConnect pairing.
type DevicePairing struct {
	ID            string
	Environment   string
	Kind          string
	CodeDigest    string
	SecretDigest  string
	AccountID     string
	OwnerSeal     string
	State         string
	ClientName    string
	ClientVersion string
	DeviceName    string
	DeviceID      string
	CredentialID  string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	ApprovedAt    time.Time
	RedeemedAt    time.Time
}

const devicePairingColumns = `id, environment, kind, code_digest, secret_digest, account_id, owner_seal, state,
	client_name, client_version, device_name, device_id, credential_id, created_at, expires_at, approved_at, redeemed_at`

// CreateDevicePairing stores a new pending pairing. maxLive bounds the live
// (pending or approved, unexpired) pairings of its kind: per account for a
// code pairing, and in the whole environment for a QuickConnect pairing,
// which no account owns yet. It first marks lapsed pairings expired and
// purges those past the retention. A live pairing holding the same code is
// ErrDevicePairingCodeTaken.
func (database *Database) CreateDevicePairing(ctx context.Context, pairing DevicePairing, maxLive int, now time.Time) error {
	pairing.Environment = normalizePolicyEnvironment(pairing.Environment)
	if !validDevicePairing(pairing) || maxLive < 1 || !pairing.ExpiresAt.After(now) {
		return ErrInvalidDevicePairing
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin device pairing: %w", err)
	}
	defer tx.Rollback()
	lockKey := "device-pairings:" + pairing.Environment + ":" + pairing.Kind
	if pairing.Kind == DevicePairingCodeKind {
		lockKey += ":" + pairing.AccountID
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, lockKey); err != nil {
		return fmt.Errorf("lock device pairings: %w", err)
	}
	stamp := grantTime(now)
	// Rows are locked in id order before they change, as revokeAccountTx
	// does: this environment-wide sweep and an account revoke can reach the
	// same lapsed rows through different indexes, and taking them in two
	// orders deadlocks one of the transactions.
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE device_pairings SET state=?
		WHERE id IN (SELECT id FROM device_pairings WHERE environment=? AND state IN (?, ?) AND expires_at<=?
			ORDER BY id FOR UPDATE)`),
		DevicePairingExpired, pairing.Environment, DevicePairingPending, DevicePairingApproved, stamp); err != nil {
		return fmt.Errorf("expire device pairings: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM device_pairings
		WHERE id IN (SELECT id FROM device_pairings WHERE environment=? AND expires_at<=? ORDER BY id FOR UPDATE)`),
		pairing.Environment, grantTime(now.Add(-DevicePairingRetention))); err != nil {
		return fmt.Errorf("purge device pairings: %w", err)
	}
	count := `SELECT COUNT(*) FROM device_pairings WHERE environment=? AND kind=? AND state IN (?, ?)`
	arguments := []any{pairing.Environment, pairing.Kind, DevicePairingPending, DevicePairingApproved}
	if pairing.Kind == DevicePairingCodeKind {
		count += ` AND account_id=?`
		arguments = append(arguments, pairing.AccountID)
	}
	var live int
	if err := tx.QueryRowContext(ctx, database.bind(count), arguments...).Scan(&live); err != nil {
		return fmt.Errorf("count device pairings: %w", err)
	}
	if live >= maxLive {
		return ErrDevicePairingLimit
	}
	inserted, err := tx.ExecContext(ctx, database.bind(`INSERT INTO device_pairings (`+devicePairingColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, '', '')
		ON CONFLICT DO NOTHING`),
		pairing.ID, pairing.Environment, pairing.Kind, pairing.CodeDigest, pairing.SecretDigest, pairing.AccountID,
		pairing.OwnerSeal, DevicePairingPending, pairing.ClientName, pairing.ClientVersion, pairing.DeviceName,
		pairing.DeviceID, stamp, grantTime(pairing.ExpiresAt))
	if err != nil {
		return fmt.Errorf("record device pairing: %w", err)
	}
	if affected, err := inserted.RowsAffected(); err != nil {
		return fmt.Errorf("record device pairing: %w", err)
	} else if affected != 1 {
		return ErrDevicePairingCodeTaken
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit device pairing: %w", err)
	}
	return nil
}

// LiveDevicePairingByCode returns the live (pending or approved, unexpired)
// pairing of the kind holding codeDigest, and false when there is none.
func (database *Database) LiveDevicePairingByCode(ctx context.Context, environment, kind, codeDigest string, now time.Time) (DevicePairing, bool, error) {
	if !validPairingDigest(codeDigest) {
		return DevicePairing{}, false, nil
	}
	return database.devicePairing(ctx, `environment=? AND kind=? AND code_digest=? AND state IN (?, ?) AND expires_at>?`,
		normalizePolicyEnvironment(environment), kind, codeDigest, DevicePairingPending, DevicePairingApproved, grantTime(now))
}

// DevicePairingBySecret returns the QuickConnect pairing whose secret digest
// is secretDigest, in any state, and false when there is none.
func (database *Database) DevicePairingBySecret(ctx context.Context, environment, secretDigest string) (DevicePairing, bool, error) {
	if !validPairingDigest(secretDigest) {
		return DevicePairing{}, false, nil
	}
	return database.devicePairing(ctx, `environment=? AND kind=? AND secret_digest=?`,
		normalizePolicyEnvironment(environment), DevicePairingQuickConnectKind, secretDigest)
}

func (database *Database) devicePairing(ctx context.Context, where string, arguments ...any) (DevicePairing, bool, error) {
	row := database.sql.QueryRowContext(ctx, database.bind(`SELECT `+devicePairingColumns+` FROM device_pairings WHERE `+where), arguments...)
	pairing, err := scanDevicePairing(row)
	if errors.Is(err, sql.ErrNoRows) {
		return DevicePairing{}, false, nil
	}
	if err != nil {
		return DevicePairing{}, false, err
	}
	return pairing, true, nil
}

// ApproveDevicePairing binds a pending, unexpired QuickConnect pairing to the
// approving account and reports whether it did. A pairing already approved,
// redeemed or lapsed is never approved again.
func (database *Database) ApproveDevicePairing(ctx context.Context, environment, id, accountID, ownerSeal string, now time.Time) (bool, error) {
	if !isLowerUUID(id) || !validGrantAccount(accountID) || ownerSeal == "" || len(ownerSeal) > 4096 {
		return false, ErrInvalidDevicePairing
	}
	environment = normalizePolicyEnvironment(environment)
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin device pairing approval: %w", err)
	}
	defer tx.Rollback()
	// The approving account's lock, before the pairing row: an account-wide
	// revocation either sees this approval and ends the pairing, or comes
	// first and the approval is a new act of the owner.
	if err := database.lockDeviceCredentials(ctx, tx, environment, accountID); err != nil {
		return false, err
	}
	stamp := grantTime(now)
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE device_pairings
		SET state=?, account_id=?, owner_seal=?, approved_at=?
		WHERE id=? AND environment=? AND kind=? AND state=? AND expires_at>?`),
		DevicePairingApproved, accountID, ownerSeal, stamp, id, environment,
		DevicePairingQuickConnectKind, DevicePairingPending, stamp)
	if err != nil {
		return false, fmt.Errorf("approve device pairing: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("approve device pairing: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit device pairing approval: %w", err)
	}
	return affected == 1, nil
}

// RedeemDevicePairing marks a live pairing in state from as redeemed and
// creates credential for its account, in one transaction: both commit or
// neither does, so a pairing is redeemed at most once and never without its
// credential. credential.AccountID must be the pairing's account. A pairing
// that is not live in state from is ErrDevicePairingNotFound, as is one an
// account-wide revocation ended; the account at its limit is
// ErrDeviceCredentialLimit and leaves the pairing redeemable.
func (database *Database) RedeemDevicePairing(ctx context.Context, environment, id, from string, credential DeviceCredential,
	limit int, now time.Time) error {
	environment = normalizePolicyEnvironment(environment)
	if !isLowerUUID(id) || from != DevicePairingPending && from != DevicePairingApproved ||
		normalizePolicyEnvironment(credential.Environment) != environment || !validGrantAccount(credential.AccountID) {
		return ErrInvalidDevicePairing
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin device pairing redemption: %w", err)
	}
	defer tx.Rollback()
	// The account's lock, before the pairing row, as account-wide revocation
	// takes it: a revocation that has begun ends this pairing first, and one
	// that begins after this commits revokes the credential made here.
	if err := database.lockDeviceCredentials(ctx, tx, environment, credential.AccountID); err != nil {
		return err
	}
	stamp := grantTime(now)
	var account string
	err = tx.QueryRowContext(ctx, database.bind(`UPDATE device_pairings SET state=?, redeemed_at=?, credential_id=?
		WHERE id=? AND environment=? AND state=? AND expires_at>? AND account_id<>'' RETURNING account_id`),
		DevicePairingRedeemed, stamp, credential.ID, id, environment, from, stamp).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDevicePairingNotFound
	}
	if err != nil {
		return fmt.Errorf("redeem device pairing: %w", err)
	}
	if account != credential.AccountID {
		return ErrInvalidDevicePairing
	}
	if err := database.createDeviceCredentialTx(ctx, tx, credential, limit, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit device pairing redemption: %w", err)
	}
	return nil
}

func scanDevicePairing(row rowScanner) (DevicePairing, error) {
	var pairing DevicePairing
	var createdAt, expiresAt, approvedAt, redeemedAt string
	if err := row.Scan(&pairing.ID, &pairing.Environment, &pairing.Kind, &pairing.CodeDigest, &pairing.SecretDigest,
		&pairing.AccountID, &pairing.OwnerSeal, &pairing.State, &pairing.ClientName, &pairing.ClientVersion,
		&pairing.DeviceName, &pairing.DeviceID, &pairing.CredentialID, &createdAt, &expiresAt, &approvedAt, &redeemedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DevicePairing{}, err
		}
		return DevicePairing{}, fmt.Errorf("read device pairing: %w", err)
	}
	for _, field := range []struct {
		value  string
		target *time.Time
	}{{createdAt, &pairing.CreatedAt}, {expiresAt, &pairing.ExpiresAt}, {approvedAt, &pairing.ApprovedAt},
		{redeemedAt, &pairing.RedeemedAt}} {
		if field.value == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, field.value)
		if err != nil {
			return DevicePairing{}, fmt.Errorf("read device pairing time: %w", err)
		}
		*field.target = parsed.UTC()
	}
	return pairing, nil
}

func validPairingDigest(digest string) bool { return len(digest) == 64 && isLowerHex(digest) }

func validDevicePairing(pairing DevicePairing) bool {
	if !isLowerUUID(pairing.ID) || !validPairingDigest(pairing.CodeDigest) ||
		!validDeviceClientField(pairing.ClientName, 100) || !validDeviceClientField(pairing.ClientVersion, 64) ||
		!validDeviceClientField(pairing.DeviceName, 100) || !validDeviceClientField(pairing.DeviceID, 100) ||
		len(pairing.OwnerSeal) > 4096 {
		return false
	}
	switch pairing.Kind {
	case DevicePairingCodeKind:
		// The owner is known when the owner makes the code.
		return pairing.SecretDigest == "" && validGrantAccount(pairing.AccountID) && pairing.OwnerSeal != ""
	case DevicePairingQuickConnectKind:
		// No owner until approval; the player polls with its secret.
		return validPairingDigest(pairing.SecretDigest) && pairing.AccountID == "" && pairing.OwnerSeal == "" &&
			strings.TrimSpace(pairing.CodeDigest) != pairing.SecretDigest
	}
	return false
}
