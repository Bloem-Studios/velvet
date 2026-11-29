package storage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestDeviceCredentialLifecycle(t *testing.T) {
	assertDeviceCredentialLifecycle(t, storagetest.Open(t))
}

func TestDeviceCredentialLimitsPerPurpose(t *testing.T) {
	assertDeviceCredentialLimits(t, storagetest.Open(t))
}

func TestConcurrentDeviceCredentialCreationKeepsTheLimit(t *testing.T) {
	assertConcurrentDeviceCredentialCreation(t, storagetest.Open(t))
}

var credentialSequence struct {
	sync.Mutex
	next int
}

func credentialFixture(account, purpose string, now time.Time) storage.DeviceCredential {
	credentialSequence.Lock()
	credentialSequence.next++
	n := credentialSequence.next
	credentialSequence.Unlock()
	return storage.DeviceCredential{ID: fmt.Sprintf("0c0c0c0c-0000-4000-8000-%012d", n), Environment: "production",
		AccountID: account, CodeDigest: fmt.Sprintf("%064x", n), OwnerSeal: "sealed-owner", DeviceName: fmt.Sprintf("Player %d", n),
		Purpose: purpose, ExpiresAt: now.Add(180 * 24 * time.Hour)}
}

func credentialAccount(letter string) string { return strings.Repeat(letter, 64) }

func assertDeviceCredentialLifecycle(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	owner, other := credentialAccount("a"), credentialAccount("b")
	first := credentialFixture(owner, storage.DeviceCredentialPurposeGeneral, now)
	if err := database.CreateDeviceCredential(ctx, first, 20, now); err != nil {
		t.Fatal(err)
	}
	second := credentialFixture(owner, storage.DeviceCredentialPurposeDeoVR, now.Add(time.Minute))
	second.ExpiresAt = now.Add(30 * 24 * time.Hour)
	if err := database.CreateDeviceCredential(ctx, second, 3, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	foreign := credentialFixture(other, storage.DeviceCredentialPurposeGeneral, now)
	if err := database.CreateDeviceCredential(ctx, foreign, 20, now); err != nil {
		t.Fatal(err)
	}
	duplicate := credentialFixture(owner, storage.DeviceCredentialPurposeGeneral, now)
	duplicate.CodeDigest = first.CodeDigest
	if err := database.CreateDeviceCredential(ctx, duplicate, 20, now); err == nil {
		t.Fatal("a second credential with the same digest was stored")
	}

	listed, err := database.ListDeviceCredentials(ctx, "production", owner, now.Add(time.Hour))
	if err != nil || len(listed) != 2 || listed[0].ID != second.ID || listed[1].ID != first.ID {
		t.Fatalf("listed %+v, %v; want newest first, own credentials only", listed, err)
	}
	if listed[1].DeviceName != first.DeviceName || listed[1].Purpose != "general" || !listed[1].CreatedAt.Equal(now) ||
		!listed[1].ExpiresAt.Equal(first.ExpiresAt) || !listed[1].LastUsedAt.IsZero() || !listed[1].OwnerSeenAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("stored credential = %+v", listed[1])
	}
	if demo, _ := database.ListDeviceCredentials(ctx, "demo", owner, now); len(demo) != 0 {
		t.Fatal("a production credential is listed in the demo environment")
	}

	found, ok, err := database.DeviceCredentialByDigest(ctx, "production", first.CodeDigest)
	if err != nil || !ok || found.ID != first.ID || found.OwnerSeal != "sealed-owner" {
		t.Fatalf("lookup = %+v %v %v", found, ok, err)
	}
	if _, ok, _ := database.DeviceCredentialByDigest(ctx, "demo", first.CodeDigest); ok {
		t.Fatal("a production credential was found from the demo environment")
	}
	if _, ok, _ := database.DeviceCredentialByDigest(ctx, "production", "not-a-digest"); ok {
		t.Fatal("a malformed digest matched")
	}

	used := now.Add(2 * time.Hour)
	if err := database.TouchDeviceCredential(ctx, first.ID, used); err != nil {
		t.Fatal(err)
	}
	if err := database.TouchDeviceCredential(ctx, first.ID, used.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	seen := now.Add(3 * time.Hour)
	if err := database.ObserveDeviceCredentialOwner(ctx, "production", owner, seen); err != nil {
		t.Fatal(err)
	}
	found, _, _ = database.DeviceCredentialByDigest(ctx, "production", first.CodeDigest)
	if !found.LastUsedAt.Equal(used) || !found.OwnerSeenAt.Equal(seen) {
		t.Fatalf("last used %v owner seen %v; an older touch must not move them back", found.LastUsedAt, found.OwnerSeenAt)
	}

	if revoked, err := database.RevokeDeviceCredential(ctx, "production", other, first.ID, "owner", now); err != nil || revoked {
		t.Fatalf("another account revoked the credential: %v %v", revoked, err)
	}
	if revoked, err := database.RevokeDeviceCredential(ctx, "production", owner, strings.ToUpper(first.ID), "owner", now); err != nil || !revoked {
		t.Fatalf("revoke = %v %v", revoked, err)
	}
	if revoked, _ := database.RevokeDeviceCredential(ctx, "production", owner, first.ID, "owner", now); revoked {
		t.Fatal("a revoked credential was revoked again")
	}
	found, ok, _ = database.DeviceCredentialByDigest(ctx, "production", first.CodeDigest)
	if !ok || found.RevokedAt.IsZero() || found.RevokedReason != "owner" {
		t.Fatalf("revoked credential = %+v", found)
	}
	if listed, _ := database.ListDeviceCredentials(ctx, "production", owner, now); len(listed) != 1 || listed[0].ID != second.ID {
		t.Fatalf("a revoked credential is still listed: %+v", listed)
	}

	count, err := database.RevokeAccountDeviceCredentials(ctx, "production", owner, "owner_disabled", now)
	if err != nil || count != 1 {
		t.Fatalf("revoke account = %d %v", count, err)
	}
	if listed, _ := database.ListDeviceCredentials(ctx, "production", other, now); len(listed) != 1 {
		t.Fatal("revoking one account touched another's credentials")
	}
	// Revoked and expired rows go on the account's next create.
	next := credentialFixture(owner, storage.DeviceCredentialPurposeGeneral, now)
	if err := database.CreateDeviceCredential(ctx, next, 20, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := database.DeviceCredentialByDigest(ctx, "production", first.CodeDigest); ok {
		t.Fatal("a revoked credential survived the account's next create")
	}
	if listed, _ := database.ListDeviceCredentials(ctx, "production", owner, next.ExpiresAt); len(listed) != 0 {
		t.Fatal("an expired credential is listed")
	}
	invalid := credentialFixture(owner, "jellyfin", now)
	if err := database.CreateDeviceCredential(ctx, invalid, 20, now); !errors.Is(err, storage.ErrInvalidDeviceCredential) {
		t.Fatalf("unknown purpose = %v", err)
	}
}

func assertDeviceCredentialLimits(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	owner := credentialAccount("c")
	for range 3 {
		if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "deovr", now), 3, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "deovr", now), 3, now); !errors.Is(err, storage.ErrDeviceCredentialLimit) {
		t.Fatalf("fourth deovr credential = %v", err)
	}
	// The deovr limit does not count against general credentials.
	var general []storage.DeviceCredential
	for range 20 {
		credential := credentialFixture(owner, "general", now)
		general = append(general, credential)
		if err := database.CreateDeviceCredential(ctx, credential, 20, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "general", now), 20, now); !errors.Is(err, storage.ErrDeviceCredentialLimit) {
		t.Fatalf("21st general credential = %v", err)
	}
	// A revoked credential frees its slot at once.
	if revoked, _ := database.RevokeDeviceCredential(ctx, "production", owner, general[0].ID, "owner", now); !revoked {
		t.Fatal("revoke failed")
	}
	if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "general", now), 20, now); err != nil {
		t.Fatalf("create after revoke = %v", err)
	}
	// So does an expired one.
	later := general[1].ExpiresAt.Add(time.Second)
	fresh := credentialFixture(owner, "general", later)
	if err := database.CreateDeviceCredential(ctx, fresh, 20, later); err != nil {
		t.Fatalf("create after expiry = %v", err)
	}
}

func assertConcurrentDeviceCredentialCreation(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	owner := credentialAccount("d")
	var wg sync.WaitGroup
	var mu sync.Mutex
	created, limited := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := database.CreateDeviceCredential(ctx, credentialFixture(owner, "deovr", now), 3, now)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				created++
			case errors.Is(err, storage.ErrDeviceCredentialLimit):
				limited++
			default:
				t.Errorf("concurrent create: %v", err)
			}
		}()
	}
	wg.Wait()
	listed, err := database.ListDeviceCredentials(ctx, "production", owner, now)
	if err != nil || len(listed) > 3 || created != len(listed) || created+limited != 8 {
		t.Fatalf("created %d, limited %d, stored %d (%v); the limit of 3 must hold", created, limited, len(listed), err)
	}
}
