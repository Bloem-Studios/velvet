package storage_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

var pairingSequence atomic.Int64

func pairingFixture(kind, account string, now time.Time, lifetime time.Duration) storage.DevicePairing {
	n := pairingSequence.Add(1)
	pairing := storage.DevicePairing{ID: fmt.Sprintf("0d0d0d0d-0000-4000-8000-%012d", n), Environment: "production",
		Kind: kind, CodeDigest: fmt.Sprintf("%064x", 1_000_000+n), ClientName: "Infuse", ClientVersion: "8.1",
		DeviceName: "Living room", DeviceID: "device-1", ExpiresAt: now.Add(lifetime)}
	if kind == storage.DevicePairingCodeKind {
		pairing.AccountID, pairing.OwnerSeal = account, "sealed-owner"
	} else {
		pairing.SecretDigest = fmt.Sprintf("%064x", 2_000_000+n)
	}
	return pairing
}

func pairedCredential(account string, now time.Time) storage.DeviceCredential {
	credential := credentialFixture(account, storage.DeviceCredentialPurposeGeneral, now)
	credential.SecretKind = storage.DeviceCredentialTokenSecret
	credential.ClientName, credential.ClientVersion, credential.DeviceID = "Infuse", "8.1", "device-1"
	credential.ExpiresAt = now.Add(90 * 24 * time.Hour)
	return credential
}

func TestPairingCodeIsRedeemedOnceIntoACredential(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	owner := credentialAccount("a")
	pairing := pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute)
	if err := database.CreateDevicePairing(ctx, pairing, 5, now); err != nil {
		t.Fatal(err)
	}
	found, ok, err := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingCodeKind, pairing.CodeDigest, now)
	if err != nil || !ok || found.ID != pairing.ID || found.State != storage.DevicePairingPending ||
		found.AccountID != owner || found.SecretDigest != "" {
		t.Fatalf("live code pairing = %+v %v %v", found, ok, err)
	}
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "demo", storage.DevicePairingCodeKind, pairing.CodeDigest, now); ok {
		t.Fatal("a pairing was visible from another environment")
	}
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingQuickConnectKind, pairing.CodeDigest, now); ok {
		t.Fatal("a code pairing was found as a QuickConnect pairing")
	}

	credential := pairedCredential(owner, now)
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingPending, credential, 20, now); err != nil {
		t.Fatal(err)
	}
	again := pairedCredential(owner, now)
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingPending, again, 20, now); !errors.Is(err, storage.ErrDevicePairingNotFound) {
		t.Fatalf("second redemption = %v, want not found", err)
	}
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingCodeKind, pairing.CodeDigest, now); ok {
		t.Fatal("a redeemed pairing is still live")
	}
	listed, err := database.ListDeviceCredentials(ctx, "production", owner, now)
	if err != nil || len(listed) != 1 || listed[0].ID != credential.ID {
		t.Fatalf("credentials after redemption = %+v %v", listed, err)
	}
	stored := listed[0]
	if stored.SecretKind != storage.DeviceCredentialTokenSecret || stored.ClientName != "Infuse" ||
		stored.ClientVersion != "8.1" || stored.DeviceID != "device-1" {
		t.Fatalf("paired credential fields = %+v", stored)
	}
}

func TestPairingRedemptionFailsWhole(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	owner := credentialAccount("a")
	for range 2 {
		if err := database.CreateDeviceCredential(ctx, credentialFixture(owner, storage.DeviceCredentialPurposeGeneral, now), 2, now); err != nil {
			t.Fatal(err)
		}
	}
	pairing := pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute)
	if err := database.CreateDevicePairing(ctx, pairing, 5, now); err != nil {
		t.Fatal(err)
	}
	// The account is at its limit: nothing is redeemed, the code still works later.
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingPending,
		pairedCredential(owner, now), 2, now); !errors.Is(err, storage.ErrDeviceCredentialLimit) {
		t.Fatalf("redemption at the limit = %v", err)
	}
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingCodeKind, pairing.CodeDigest, now); !ok {
		t.Fatal("a refused redemption used up the pairing")
	}
	// A credential for another account than the pairing's is refused.
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingPending,
		pairedCredential(credentialAccount("b"), now), 20, now); !errors.Is(err, storage.ErrInvalidDevicePairing) {
		t.Fatalf("redemption for another account = %v", err)
	}
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingCodeKind, pairing.CodeDigest, now); !ok {
		t.Fatal("a mismatched redemption used up the pairing")
	}
	// Expired: not live, not redeemable.
	later := now.Add(15 * time.Minute)
	if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", storage.DevicePairingCodeKind, pairing.CodeDigest, later); ok {
		t.Fatal("an expired pairing is live")
	}
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingPending,
		pairedCredential(owner, later), 20, later); !errors.Is(err, storage.ErrDevicePairingNotFound) {
		t.Fatalf("expired redemption = %v", err)
	}
}

func TestQuickConnectPairingIsApprovedOnceThenRedeemedOnce(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	owner, other := credentialAccount("a"), credentialAccount("b")
	pairing := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
	if err := database.CreateDevicePairing(ctx, pairing, 100, now); err != nil {
		t.Fatal(err)
	}
	bySecret, ok, err := database.DevicePairingBySecret(ctx, "production", pairing.SecretDigest)
	if err != nil || !ok || bySecret.State != storage.DevicePairingPending || bySecret.AccountID != "" {
		t.Fatalf("pending pairing by secret = %+v %v %v", bySecret, ok, err)
	}
	// Not redeemable before approval.
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingApproved,
		pairedCredential(owner, now), 20, now); !errors.Is(err, storage.ErrDevicePairingNotFound) {
		t.Fatalf("redemption before approval = %v", err)
	}
	if approved, err := database.ApproveDevicePairing(ctx, "production", pairing.ID, owner, "sealed-owner", now); err != nil || !approved {
		t.Fatalf("approve = %v %v", approved, err)
	}
	if approved, err := database.ApproveDevicePairing(ctx, "production", pairing.ID, other, "sealed-other", now); err != nil || approved {
		t.Fatalf("second approval by another account = %v %v", approved, err)
	}
	bySecret, _, _ = database.DevicePairingBySecret(ctx, "production", pairing.SecretDigest)
	if bySecret.State != storage.DevicePairingApproved || bySecret.AccountID != owner || bySecret.OwnerSeal != "sealed-owner" ||
		bySecret.ApprovedAt.IsZero() {
		t.Fatalf("approved pairing = %+v", bySecret)
	}
	credential := pairedCredential(owner, now)
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingApproved, credential, 20, now); err != nil {
		t.Fatal(err)
	}
	if err := database.RedeemDevicePairing(ctx, "production", pairing.ID, storage.DevicePairingApproved,
		pairedCredential(owner, now), 20, now); !errors.Is(err, storage.ErrDevicePairingNotFound) {
		t.Fatalf("second redemption = %v", err)
	}
	bySecret, _, _ = database.DevicePairingBySecret(ctx, "production", pairing.SecretDigest)
	if bySecret.State != storage.DevicePairingRedeemed || bySecret.CredentialID != credential.ID || bySecret.RedeemedAt.IsZero() {
		t.Fatalf("redeemed pairing = %+v", bySecret)
	}

	// A lapsed pending pairing cannot be approved.
	lapsing := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
	if err := database.CreateDevicePairing(ctx, lapsing, 100, now); err != nil {
		t.Fatal(err)
	}
	if approved, _ := database.ApproveDevicePairing(ctx, "production", lapsing.ID, owner, "sealed", now.Add(10*time.Minute)); approved {
		t.Fatal("an expired QuickConnect pairing was approved")
	}
}

func TestLivePairingCodesAreUniqueAndBounded(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	first := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
	if err := database.CreateDevicePairing(ctx, first, 2, now); err != nil {
		t.Fatal(err)
	}
	clash := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
	clash.CodeDigest = first.CodeDigest
	if err := database.CreateDevicePairing(ctx, clash, 2, now); !errors.Is(err, storage.ErrDevicePairingCodeTaken) {
		t.Fatalf("clashing live code = %v", err)
	}
	if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute), 2, now); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute), 2, now); !errors.Is(err, storage.ErrDevicePairingLimit) {
		t.Fatalf("third live QuickConnect pairing = %v", err)
	}
	// Once the first lapses its code is free again and the bound has room.
	later := now.Add(10 * time.Minute)
	reuse := pairingFixture(storage.DevicePairingQuickConnectKind, "", later, 10*time.Minute)
	reuse.CodeDigest = first.CodeDigest
	if err := database.CreateDevicePairing(ctx, reuse, 2, later); err != nil {
		t.Fatalf("reusing a lapsed code = %v", err)
	}
	lapsed, ok, _ := database.DevicePairingBySecret(ctx, "production", first.SecretDigest)
	if !ok || lapsed.State != storage.DevicePairingExpired {
		t.Fatalf("lapsed pairing = %+v %v", lapsed, ok)
	}
	// A day past expiry the row is purged.
	purgeAt := later.Add(storage.DevicePairingRetention)
	if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingQuickConnectKind, "", purgeAt, 10*time.Minute), 2, purgeAt); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := database.DevicePairingBySecret(ctx, "production", first.SecretDigest); ok {
		t.Fatal("a pairing outlived its retention")
	}

	// Code pairings are bounded per account, not per environment.
	owner, other := credentialAccount("c"), credentialAccount("d")
	for range 2 {
		if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute), 2, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute), 2, now); !errors.Is(err, storage.ErrDevicePairingLimit) {
		t.Fatalf("third live code for one account = %v", err)
	}
	if err := database.CreateDevicePairing(ctx, pairingFixture(storage.DevicePairingCodeKind, other, now, 15*time.Minute), 2, now); err != nil {
		t.Fatalf("another account's code = %v", err)
	}
}

func TestConcurrentQuickConnectApprovalBindsOneAccount(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	pairing := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
	if err := database.CreateDevicePairing(ctx, pairing, 100, now); err != nil {
		t.Fatal(err)
	}
	var approvals atomic.Int64
	var wait sync.WaitGroup
	for _, letter := range []string{"a", "b", "c", "d", "e", "f"} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if ok, err := database.ApproveDevicePairing(ctx, "production", pairing.ID, credentialAccount(letter), "seal-"+letter, now); err == nil && ok {
				approvals.Add(1)
			}
		}()
	}
	wait.Wait()
	if approvals.Load() != 1 {
		t.Fatalf("%d approvals bound the pairing, want 1", approvals.Load())
	}
}

func TestInvalidPairingsAreRefused(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	cases := map[string]func(*storage.DevicePairing){
		"code without owner": func(p *storage.DevicePairing) {
			p.Kind, p.AccountID, p.OwnerSeal, p.SecretDigest = storage.DevicePairingCodeKind, "", "", ""
		},
		"quick connect with owner": func(p *storage.DevicePairing) { p.AccountID, p.OwnerSeal = credentialAccount("a"), "seal" },
		"quick connect no secret":  func(p *storage.DevicePairing) { p.SecretDigest = "" },
		"raw code":                 func(p *storage.DevicePairing) { p.CodeDigest = "123456" },
		"unknown kind":             func(p *storage.DevicePairing) { p.Kind = "password" },
		"control in client":        func(p *storage.DevicePairing) { p.ClientName = "Infuse\n" },
		"expired":                  func(p *storage.DevicePairing) { p.ExpiresAt = now },
	}
	for name, mutate := range cases {
		pairing := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
		mutate(&pairing)
		if err := database.CreateDevicePairing(ctx, pairing, 100, now); !errors.Is(err, storage.ErrInvalidDevicePairing) {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	token := pairedCredential(credentialAccount("a"), now)
	token.Purpose = storage.DeviceCredentialPurposeDeoVR
	if err := database.CreateDeviceCredential(ctx, token, 20, now); !errors.Is(err, storage.ErrInvalidDeviceCredential) {
		t.Errorf("a DeoVR token credential = %v, want invalid", err)
	}
}

func TestAdministratorsListAndRevokeAnyAccountsCredentials(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	owner, other := credentialAccount("a"), credentialAccount("b")
	mine := credentialFixture(owner, storage.DeviceCredentialPurposeGeneral, now)
	theirs := pairedCredential(other, now.Add(time.Minute))
	demo := credentialFixture(other, storage.DeviceCredentialPurposeGeneral, now)
	demo.Environment = "demo"
	for index, credential := range []storage.DeviceCredential{mine, theirs, demo} {
		if err := database.CreateDeviceCredential(ctx, credential, 20, now.Add(time.Duration(index)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	all, err := database.ListAllDeviceCredentials(ctx, "production", now.Add(time.Hour))
	if err != nil || len(all) != 2 || all[0].ID != theirs.ID || all[1].ID != mine.ID || all[0].AccountID != other {
		t.Fatalf("all credentials = %+v %v", all, err)
	}
	account, revoked, err := database.RevokeAnyDeviceCredential(ctx, "production", theirs.ID, "administrator", now.Add(time.Hour))
	if err != nil || !revoked || account != other {
		t.Fatalf("revoke any = %q %v %v", account, revoked, err)
	}
	if _, revoked, _ := database.RevokeAnyDeviceCredential(ctx, "production", theirs.ID, "administrator", now.Add(time.Hour)); revoked {
		t.Fatal("a revoked credential was revoked again")
	}
	if _, revoked, _ := database.RevokeAnyDeviceCredential(ctx, "production", demo.ID, "administrator", now.Add(time.Hour)); revoked {
		t.Fatal("a credential of another environment was revoked")
	}
	all, _ = database.ListAllDeviceCredentials(ctx, "production", now.Add(time.Hour))
	if len(all) != 1 || all[0].ID != mine.ID {
		t.Fatalf("all credentials after revoke = %+v", all)
	}
}

func TestIdleCredentialUseMovesItsExpiry(t *testing.T) {
	database := storagetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	idle := 90 * 24 * time.Hour
	owner := credentialAccount("a")
	credential := pairedCredential(owner, now)
	if err := database.CreateDeviceCredential(ctx, credential, 20, now); err != nil {
		t.Fatal(err)
	}
	used := now.Add(80 * 24 * time.Hour)
	if err := database.TouchIdleDeviceCredential(ctx, credential.ID, used, idle); err != nil {
		t.Fatal(err)
	}
	stored, _, _ := database.DeviceCredentialByDigest(ctx, "production", credential.CodeDigest)
	if !stored.LastUsedAt.Equal(used) || !stored.ExpiresAt.Equal(used.Add(idle)) {
		t.Fatalf("after use: last used %v, expires %v", stored.LastUsedAt, stored.ExpiresAt)
	}
	// An older use never moves it back.
	if err := database.TouchIdleDeviceCredential(ctx, credential.ID, used.Add(-time.Hour), idle); err != nil {
		t.Fatal(err)
	}
	stored, _, _ = database.DeviceCredentialByDigest(ctx, "production", credential.CodeDigest)
	if !stored.ExpiresAt.Equal(used.Add(idle)) {
		t.Fatalf("an older use moved the expiry to %v", stored.ExpiresAt)
	}
	// A revoked credential is never revived.
	if _, err := database.RevokeDeviceCredential(ctx, "production", owner, credential.ID, "owner", used); err != nil {
		t.Fatal(err)
	}
	if err := database.TouchIdleDeviceCredential(ctx, credential.ID, used.Add(time.Hour), idle); err != nil {
		t.Fatal(err)
	}
	stored, _, _ = database.DeviceCredentialByDigest(ctx, "production", credential.CodeDigest)
	if !stored.ExpiresAt.Equal(used.Add(idle)) || !stored.LastUsedAt.Equal(used) {
		t.Fatalf("a revoked credential was touched: %+v", stored)
	}
	// An expired credential is never revived either.
	lapsed := pairedCredential(owner, now)
	if err := database.CreateDeviceCredential(ctx, lapsed, 20, now); err != nil {
		t.Fatal(err)
	}
	if err := database.TouchIdleDeviceCredential(ctx, lapsed.ID, now.Add(idle), idle); err != nil {
		t.Fatal(err)
	}
	stored, _, _ = database.DeviceCredentialByDigest(ctx, "production", lapsed.CodeDigest)
	if !stored.ExpiresAt.Equal(lapsed.ExpiresAt) {
		t.Fatalf("an expired credential was revived to %v", stored.ExpiresAt)
	}
}
