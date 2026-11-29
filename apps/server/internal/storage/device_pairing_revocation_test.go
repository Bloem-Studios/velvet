package storage_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// accountRevocations are the two storage paths that revoke every credential
// of an account: RevokeAccountDeviceCredentials (sign out everywhere, an
// administrator, an owner seen without a role) and RevokeAccountOnLogout
// (an identity provider's back-channel logout).
var accountRevocations = []struct {
	name   string
	revoke func(ctx context.Context, database *storage.Database, account string, now time.Time) (int64, error)
}{
	{"account", func(ctx context.Context, database *storage.Database, account string, now time.Time) (int64, error) {
		return database.RevokeAccountDeviceCredentials(ctx, "production", account, "owner", now)
	}},
	{"logout", func(ctx context.Context, database *storage.Database, account string, now time.Time) (int64, error) {
		revoked, claimed, err := database.RevokeAccountOnLogout(ctx, "production", logoutDigest(),
			now.Add(time.Hour), account, "owner_logout", now)
		if err == nil && !claimed {
			err = errors.New("logout token id was not claimed")
		}
		return revoked, err
	}},
}

var logoutSequence struct {
	sync.Mutex
	next int
}

func logoutDigest() string {
	logoutSequence.Lock()
	defer logoutSequence.Unlock()
	logoutSequence.next++
	return fmt.Sprintf("%064x", 3_000_000+logoutSequence.next)
}

func TestAccountRevocationEndsTheAccountsLivePairings(t *testing.T) {
	for _, path := range accountRevocations {
		t.Run(path.name, func(t *testing.T) {
			database := storagetest.Open(t)
			ctx := context.Background()
			now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
			owner, other := credentialAccount("a"), credentialAccount("b")

			code := pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute)
			if err := database.CreateDevicePairing(ctx, code, 5, now); err != nil {
				t.Fatal(err)
			}
			quick := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
			if err := database.CreateDevicePairing(ctx, quick, 100, now); err != nil {
				t.Fatal(err)
			}
			if ok, err := database.ApproveDevicePairing(ctx, "production", quick.ID, owner, "sealed-owner", now); err != nil || !ok {
				t.Fatalf("approve = %v %v", ok, err)
			}
			// Another account's code and a QuickConnect pairing nobody has
			// approved yet are not the owner's: they stay live.
			othersCode := pairingFixture(storage.DevicePairingCodeKind, other, now, 15*time.Minute)
			if err := database.CreateDevicePairing(ctx, othersCode, 5, now); err != nil {
				t.Fatal(err)
			}
			unapproved := pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
			if err := database.CreateDevicePairing(ctx, unapproved, 100, now); err != nil {
				t.Fatal(err)
			}

			later := now.Add(time.Minute)
			if _, err := path.revoke(ctx, database, owner, later); err != nil {
				t.Fatal(err)
			}
			after := later.Add(time.Minute)
			if err := database.RedeemDevicePairing(ctx, "production", code.ID, storage.DevicePairingPending,
				pairedCredential(owner, after), 20, after); !errors.Is(err, storage.ErrDevicePairingNotFound) {
				t.Fatalf("pairing code redeemed after revocation = %v, want not found", err)
			}
			if err := database.RedeemDevicePairing(ctx, "production", quick.ID, storage.DevicePairingApproved,
				pairedCredential(owner, after), 20, after); !errors.Is(err, storage.ErrDevicePairingNotFound) {
				t.Fatalf("approved QuickConnect redeemed after revocation = %v, want not found", err)
			}
			for _, ended := range []storage.DevicePairing{code, quick} {
				if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", ended.Kind, ended.CodeDigest, after); ok {
					t.Fatalf("%s pairing is still live after revocation", ended.Kind)
				}
				if ended.Kind == storage.DevicePairingQuickConnectKind {
					found, ok, err := database.DevicePairingBySecret(ctx, "production", ended.SecretDigest)
					if err != nil || !ok || found.State != storage.DevicePairingExpired {
						t.Fatalf("QuickConnect pairing after revocation = %+v %v %v", found, ok, err)
					}
				}
			}
			if listed, err := database.ListDeviceCredentials(ctx, "production", owner, after); err != nil || len(listed) != 0 {
				t.Fatalf("owner's credentials after revocation = %+v %v", listed, err)
			}

			if err := database.RedeemDevicePairing(ctx, "production", othersCode.ID, storage.DevicePairingPending,
				pairedCredential(other, after), 20, after); err != nil {
				t.Fatalf("another account's code = %v", err)
			}
			if ok, err := database.ApproveDevicePairing(ctx, "production", unapproved.ID, other, "sealed-other", after); err != nil || !ok {
				t.Fatalf("an unapproved QuickConnect pairing = %v %v", ok, err)
			}
		})
	}
}

// TestRevocationAndRedemptionNeverLeaveASurvivingCredential races an
// account-wide revocation against a redemption of the account's pairing:
// either the redemption commits first and the revocation revokes its
// credential, or the revocation ends the pairing first and the redemption
// fails. The owner never keeps a live credential.
func TestRevocationAndRedemptionNeverLeaveASurvivingCredential(t *testing.T) {
	for _, path := range accountRevocations {
		t.Run(path.name, func(t *testing.T) {
			database := storagetest.Open(t)
			ctx := context.Background()
			now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
			owner := credentialAccount("c")
			outcomes := map[string]int{}
			// At least 24 rounds, and more (up to 240) until both orders
			// have happened: a run where one side always wins proves less.
			bothOrders := func() bool { return outcomes["redeemed first"] > 0 && outcomes["revoked first"] > 0 }
			for round := 0; round < 24 || (round < 240 && !bothOrders()); round++ {
				pairing := pairingFixture(storage.DevicePairingCodeKind, owner, now, 15*time.Minute)
				from := storage.DevicePairingPending
				if round%2 == 1 {
					pairing = pairingFixture(storage.DevicePairingQuickConnectKind, "", now, 10*time.Minute)
					from = storage.DevicePairingApproved
				}
				if err := database.CreateDevicePairing(ctx, pairing, 100, now); err != nil {
					t.Fatal(err)
				}
				if from == storage.DevicePairingApproved {
					if ok, err := database.ApproveDevicePairing(ctx, "production", pairing.ID, owner, "sealed-owner", now); err != nil || !ok {
						t.Fatalf("approve = %v %v", ok, err)
					}
				}
				credential := pairedCredential(owner, now)
				start := make(chan struct{})
				var wait sync.WaitGroup
				var redeemErr, revokeErr error
				wait.Add(2)
				go func() {
					defer wait.Done()
					<-start
					redeemErr = database.RedeemDevicePairing(ctx, "production", pairing.ID, from, credential, 20, now)
				}()
				go func() {
					defer wait.Done()
					<-start
					_, revokeErr = path.revoke(ctx, database, owner, now)
				}()
				close(start)
				wait.Wait()
				if revokeErr != nil {
					t.Fatalf("round %d: revoke = %v", round, revokeErr)
				}
				switch {
				case redeemErr == nil:
					outcomes["redeemed first"]++
				case errors.Is(redeemErr, storage.ErrDevicePairingNotFound):
					outcomes["revoked first"]++
				default:
					t.Fatalf("round %d: redeem = %v", round, redeemErr)
				}
				listed, err := database.ListDeviceCredentials(ctx, "production", owner, now)
				if err != nil {
					t.Fatal(err)
				}
				if len(listed) != 0 {
					t.Fatalf("round %d: a credential survived the revocation: %+v", round, listed)
				}
				if _, ok, _ := database.LiveDevicePairingByCode(ctx, "production", pairing.Kind, pairing.CodeDigest, now); ok {
					t.Fatalf("round %d: the pairing is still live", round)
				}
			}
			t.Logf("outcomes: %v", outcomes)
			if !bothOrders() {
				t.Fatalf("outcomes %v: both orders must happen to prove a redemption that commits first is revoked", outcomes)
			}
		})
	}
}

// TestCreatingAPairingAndAnAccountRevokeDoNotDeadlock: creating a pairing
// sweeps the environment's lapsed rows while an account revoke ends that
// account's live ones, lapsed included, and both succeed when they run
// together. Both lock those rows in id order; that ordering,
// not this test, is what rules out a deadlock on a large table, where the two
// statements can reach the rows through different indexes. A small test
// table does not reproduce the opposite orders, so this is a guard that the
// concurrent path keeps working, not a proof.
func TestCreatingAPairingAndAnAccountRevokeDoNotDeadlock(t *testing.T) {
	for _, path := range accountRevocations {
		t.Run(path.name, func(t *testing.T) {
			database := storagetest.Open(t)
			ctx := context.Background()
			owner := credentialAccount("d")
			for round := range 20 {
				then := time.Date(2026, 11, 28, 10, round, 0, 0, time.UTC)
				for range 4 {
					if err := database.CreateDevicePairing(ctx,
						pairingFixture(storage.DevicePairingCodeKind, owner, then, 30*time.Second), 100, then); err != nil {
						t.Fatal(err)
					}
				}
				later := then.Add(45 * time.Second)
				start := make(chan struct{})
				var wait sync.WaitGroup
				var createErr, revokeErr error
				wait.Add(2)
				go func() {
					defer wait.Done()
					<-start
					createErr = database.CreateDevicePairing(ctx,
						pairingFixture(storage.DevicePairingQuickConnectKind, "", later, 10*time.Minute), 100, later)
				}()
				go func() {
					defer wait.Done()
					<-start
					_, revokeErr = path.revoke(ctx, database, owner, later)
				}()
				close(start)
				wait.Wait()
				if createErr != nil || revokeErr != nil {
					t.Fatalf("round %d: create = %v, revoke = %v", round, createErr, revokeErr)
				}
			}
		})
	}
}
