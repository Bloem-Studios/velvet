package storage_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestDeviceCredentialRetirements(t *testing.T) {
	assertDeviceCredentialRetirements(t, storagetest.Open(t))
}

func TestALogoutClaimsItsTokenAndRevokesAtomically(t *testing.T) {
	assertLogoutRevocation(t, storagetest.Open(t))
}

func assertDeviceCredentialRetirements(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	owner := credentialAccount("e")
	revoked := credentialFixture(owner, "general", now)
	expiring := credentialFixture(owner, "general", now)
	expiring.ExpiresAt = now.Add(time.Hour)
	live := credentialFixture(owner, "general", now)
	for _, credential := range []storage.DeviceCredential{revoked, expiring, live} {
		if err := database.CreateDeviceCredential(ctx, credential, 20, now); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := database.RevokeDeviceCredential(ctx, "production", owner, revoked.ID, "owner", now); !ok || err != nil {
		t.Fatalf("revoke = %v %v", ok, err)
	}
	// A revoked credential that still has its row is not a retirement yet.
	if retired, _ := database.DeviceCredentialRetired(ctx, "production", revoked.CodeDigest, now); retired {
		t.Fatal("a credential with a row was reported retired")
	}
	later := now.Add(2 * time.Hour)
	if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "general", later), 20, later); err != nil {
		t.Fatal(err)
	}
	for name, digest := range map[string]string{"revoked": revoked.CodeDigest, "expired": expiring.CodeDigest} {
		if _, found, _ := database.DeviceCredentialByDigest(ctx, "production", digest); found {
			t.Fatalf("the %s row survived the replacement's creation", name)
		}
		if retired, err := database.DeviceCredentialRetired(ctx, "production", digest, later); err != nil || !retired {
			t.Fatalf("the %s credential's digest was forgotten: %v %v", name, retired, err)
		}
	}
	for name, digest := range map[string]string{"live": live.CodeDigest, "unknown": strings.Repeat("f", 64), "malformed": "x"} {
		if retired, _ := database.DeviceCredentialRetired(ctx, "production", digest, later); retired {
			t.Fatalf("a %s digest was reported retired", name)
		}
	}
	if retired, _ := database.DeviceCredentialRetired(ctx, "demo", revoked.CodeDigest, later); retired {
		t.Fatal("a retirement crossed environments")
	}
	// A retirement lasts for the credential's own expiry plus the margin.
	edge := expiring.ExpiresAt.Add(storage.DeviceCredentialRetirementMargin)
	if retired, _ := database.DeviceCredentialRetired(ctx, "production", expiring.CodeDigest, edge.Add(-time.Second)); !retired {
		t.Fatal("a retirement lapsed before its margin")
	}
	if retired, _ := database.DeviceCredentialRetired(ctx, "production", expiring.CodeDigest, edge); retired {
		t.Fatal("a retirement outlived its margin")
	}
	if retired, _ := database.DeviceCredentialRetired(ctx, "production", revoked.CodeDigest, edge); !retired {
		t.Fatal("the revoked credential's retirement follows its own, later expiry")
	}
}

func assertLogoutRevocation(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	owner, other := credentialAccount("7"), credentialAccount("8")
	digest := strings.Repeat("1", 64)
	until := now.Add(12 * time.Minute)
	active := func(account string) int {
		t.Helper()
		listed, err := database.ListDeviceCredentials(ctx, "production", account, now)
		if err != nil {
			t.Fatal(err)
		}
		return len(listed)
	}
	for _, account := range []string{owner, owner, other} {
		if err := database.CreateDeviceCredential(ctx, credentialFixture(account, "general", now), 20, now); err != nil {
			t.Fatal(err)
		}
	}

	// A failure between the claim and the revocation rolls both back.
	restore := storage.FailLogoutRevocationAfterClaim(errors.New("injected failure"))
	if _, _, err := database.RevokeAccountOnLogout(ctx, "production", digest, until, owner, "owner_logout", now); err == nil {
		restore()
		t.Fatal("the injected failure was not reported")
	}
	restore()
	if active(owner) != 2 {
		t.Fatal("a rolled-back logout revoked credentials")
	}

	// The retry finds no claim; concurrent deliveries revoke once.
	var wg sync.WaitGroup
	var mu sync.Mutex
	claims, revokedTotal := 0, int64(0)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			revoked, claimed, err := database.RevokeAccountOnLogout(ctx, "production", digest, until, owner, "owner_logout", now)
			if err != nil && !strings.Contains(err.Error(), "locked") && !strings.Contains(err.Error(), "busy") {
				t.Errorf("logout: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if claimed {
				claims++
				revokedTotal += revoked
			}
		}()
	}
	wg.Wait()
	if claims != 1 || revokedTotal != 2 || active(owner) != 0 || active(other) != 1 {
		t.Fatalf("%d claims revoked %d; owner has %d, other %d active", claims, revokedTotal, active(owner), active(other))
	}

	// A replay of the committed logout changes nothing: a player paired since stays.
	paired := credentialFixture(owner, "general", now)
	if err := database.CreateDeviceCredential(ctx, paired, 20, now); err != nil {
		t.Fatal(err)
	}
	if revoked, claimed, err := database.RevokeAccountOnLogout(ctx, "production", digest, until, owner, "owner_logout", now); err != nil || claimed || revoked != 0 {
		t.Fatalf("a replay = %d %v %v", revoked, claimed, err)
	}
	if active(owner) != 1 {
		t.Fatal("a replayed logout revoked a credential paired after it")
	}
	// Ids are per environment, and lapse after their window.
	if _, claimed, _ := database.RevokeAccountOnLogout(ctx, "demo", digest, until, owner, "owner_logout", now); !claimed {
		t.Fatal("another environment shares logout token ids")
	}
	if _, claimed, _ := database.RevokeAccountOnLogout(ctx, "production", digest, until.Add(time.Hour), owner, "owner_logout", until); !claimed {
		t.Fatal("a lapsed id was still remembered")
	}
	if _, _, err := database.RevokeAccountOnLogout(ctx, "production", "short", until, owner, "owner_logout", now); err == nil {
		t.Fatal("a malformed digest was accepted")
	}
}
