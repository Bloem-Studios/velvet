package devicecredential_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/devicecredential"
)

// Every account-wide revocation ends the account's pairings: a pairing code
// made, or a QuickConnect pairing approved, before it is never redeemed into
// a credential after it.
func TestAccountRevocationEndsPairingsMadeBeforeIt(t *testing.T) {
	paths := []struct {
		name   string
		revoke func(ctx context.Context, f *pairedFixture) error
	}{
		{"sign out everywhere", func(ctx context.Context, f *pairedFixture) error {
			_, err := f.service.RevokeAccount(ctx, f.owner.AccountID, devicecredential.ReasonOwner)
			return err
		}},
		{"administrator", func(ctx context.Context, f *pairedFixture) error {
			_, err := f.service.RevokeAccount(ctx, f.owner.AccountID, devicecredential.ReasonAdministrator)
			return err
		}},
		{"owner without a role", func(ctx context.Context, f *pairedFixture) error {
			f.service.ObserveOwner(ctx, f.owner, false)
			return nil
		}},
		{"identity provider logout", func(ctx context.Context, f *pairedFixture) error {
			_, _, err := f.service.RevokeOnLogout(ctx, f.owner.Issuer, f.owner.Subject, "jti-revocation", f.now.Add(time.Hour))
			return err
		}},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			f := newPairedFixture(t)
			ctx := context.Background()
			code, err := f.service.CreatePairingCode(ctx, f.owner)
			if err != nil {
				t.Fatal(err)
			}
			started, err := f.service.InitiateQuickConnect(ctx, player)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.ApproveQuickConnect(ctx, f.owner, started.Code); err != nil {
				t.Fatal(err)
			}

			f.now = f.now.Add(time.Minute)
			if err := path.revoke(ctx, f); err != nil {
				t.Fatal(err)
			}
			f.now = f.now.Add(time.Minute)

			if issued, err := f.service.RedeemPairingCode(ctx, code.Code, "198.51.100.7", player); !errors.Is(err, devicecredential.ErrRejected) {
				t.Fatalf("pairing code redeemed after revocation = %+v %v, want rejected", issued.Credential, err)
			}
			if _, err := f.service.QuickConnectStatus(ctx, started.Secret); !errors.Is(err, devicecredential.ErrPairingNotFound) {
				t.Fatalf("QuickConnect status after revocation = %v, want not found", err)
			}
			if issued, err := f.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{}); !errors.Is(err, devicecredential.ErrRejected) {
				t.Fatalf("approved QuickConnect redeemed after revocation = %+v %v, want rejected", issued.Credential, err)
			}
			if listed, err := f.service.List(ctx, f.owner.AccountID); err != nil || len(listed) != 0 {
				t.Fatalf("credentials after revocation = %+v %v", listed, err)
			}

			// The owner can pair again afterwards.
			again, err := f.service.CreatePairingCode(ctx, f.owner)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.RedeemPairingCode(ctx, again.Code, "198.51.100.7", player); err != nil {
				t.Fatalf("a code made after revocation = %v", err)
			}
		})
	}
}
