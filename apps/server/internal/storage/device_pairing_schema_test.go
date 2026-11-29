package storage_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestPairingColumnsRefuseUnknownKindsAndStates(t *testing.T) {
	_, dsn := storagetest.OpenDSN(t)
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	ctx := context.Background()
	insert := func(kind, state string) error {
		_, err := raw.ExecContext(ctx, `INSERT INTO device_pairings (id, environment, kind, code_digest, state, created_at, expires_at)
			VALUES ($1, 'production', $2, $3, $4, '2026-11-28T10:00:00Z', '2026-11-28T10:15:00Z')`,
			fmt.Sprintf("0e0e0e0e-0000-4000-8000-%012d", pairingSequence.Add(1)), kind,
			fmt.Sprintf("%064x", 4_000_000+pairingSequence.Add(1)), state)
		return err
	}
	if err := insert(storage.DevicePairingCodeKind, storage.DevicePairingPending); err != nil {
		t.Fatalf("a valid pairing row = %v", err)
	}
	for _, bad := range [][2]string{{"password", storage.DevicePairingPending}, {storage.DevicePairingCodeKind, "revoked"}} {
		if err := insert(bad[0], bad[1]); err == nil || !strings.Contains(err.Error(), "check") {
			t.Fatalf("pairing kind %q state %q = %v, want a check violation", bad[0], bad[1], err)
		}
	}
	credential := credentialFixture(credentialAccount("d"), storage.DeviceCredentialPurposeGeneral, time.Now())
	_, err = raw.ExecContext(ctx, `INSERT INTO user_device_credentials (id, environment, account_id, code_digest, owner_seal,
		device_name, purpose, created_at, last_used_at, expires_at, owner_seen_at, revoked_at, revoked_reason, secret_kind)
		VALUES ($1, 'production', $2, $3, 'sealed', 'Player', 'general', '2026-11-28T10:00:00Z', '', '2027-05-28T10:00:00Z',
		'2026-11-28T10:00:00Z', '', '', 'password')`, credential.ID, credential.AccountID, credential.CodeDigest)
	if err == nil || !strings.Contains(err.Error(), "check") {
		t.Fatalf("credential secret kind %q = %v, want a check violation", "password", err)
	}
}
