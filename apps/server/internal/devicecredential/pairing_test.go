package devicecredential_test

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Velvet-Project/velvet-server/internal/devicecredential"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

var player = devicecredential.Client{ClientName: "Infuse", ClientVersion: "8.1", DeviceName: "Living room TV", DeviceID: "abc123"}

// pairedFixture is fixture with direct SQL access, to check what rows hold.
type pairedFixture struct {
	*fixture
	sql *sql.DB
}

func newPairedFixture(t *testing.T) *pairedFixture {
	t.Helper()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(context.Background(), storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	store := &countingStore{Database: database}
	service, err := devicecredential.New(store, testKey, "production", 0)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, service: service, store: store, now: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
		owner: devicecredential.Owner{Issuer: "https://id.example", Subject: "owner-subject",
			AccountID: devicecredential.OwnerAccountID("https://id.example", "owner-subject")}}
	service.SetClock(func() time.Time { return f.now })
	return &pairedFixture{fixture: f, sql: raw}
}

// rows returns every stored text value of the two tables, to check that no
// code, secret, token or owner identity is in them.
func (f *pairedFixture) rows() []string {
	f.t.Helper()
	var values []string
	for _, table := range []string{"device_pairings", "user_device_credentials"} {
		rows, err := f.sql.Query(`SELECT row_to_json(t)::text FROM ` + table + ` t`)
		if err != nil {
			f.t.Fatal(err)
		}
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				f.t.Fatal(err)
			}
			values = append(values, value)
		}
		rows.Close()
	}
	return values
}

func (f *pairedFixture) assertNotStored(secrets ...string) {
	f.t.Helper()
	for _, row := range f.rows() {
		for _, secret := range secrets {
			if secret != "" && strings.Contains(strings.ToLower(row), strings.ToLower(secret)) {
				f.t.Fatalf("a stored row holds %q: %s", secret, row)
			}
		}
	}
}

func TestPairingCodeRedeemsOnceIntoAToken(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	code, err := f.service.CreatePairingCode(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}$`).MatchString(code.Code) {
		t.Fatalf("pairing code %q is not grouped for typing", code.Code)
	}
	if !code.ExpiresAt.Equal(f.now.Add(15 * time.Minute)) {
		t.Fatalf("pairing code expires %v", code.ExpiresAt)
	}
	f.now = f.now.Add(5 * time.Minute)
	// Typed in another case with spaces: still the code.
	typed := strings.ToUpper(strings.ReplaceAll(code.Code, "-", " "))
	issued, err := f.service.RedeemPairingCode(ctx, typed, "198.51.100.7", player)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(issued.Token) {
		t.Fatalf("token %q is not 32 random bytes in hex", issued.Token)
	}
	if issued.Owner != f.owner || issued.Credential.SecretKind != storage.DeviceCredentialTokenSecret ||
		issued.Credential.ClientName != "Infuse" || issued.Credential.DeviceName != "Living room TV" ||
		!issued.Credential.ExpiresAt.Equal(f.now.Add(90*24*time.Hour)) {
		t.Fatalf("issued = %+v", issued)
	}
	if _, err := f.service.RedeemPairingCode(ctx, code.Code, "198.51.100.7", player); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("second redemption = %v, want rejected", err)
	}
	authenticated, err := f.service.AuthenticateToken(ctx, issued.Token)
	if err != nil || authenticated.Owner != f.owner || authenticated.Credential.ID != issued.Credential.ID {
		t.Fatalf("token authentication = %+v %v", authenticated, err)
	}
	// The owner was seen when the owner made the code, not when the player redeemed it.
	if !authenticated.Credential.OwnerSeenAt.Equal(f.now.Add(-5 * time.Minute)) {
		t.Fatalf("owner seen at %v", authenticated.Credential.OwnerSeenAt)
	}
	f.assertNotStored(issued.Token, strings.ReplaceAll(code.Code, "-", ""), f.owner.Subject, f.owner.Issuer)
	// A username-and-code check never accepts a token, and the other way round.
	if _, err := f.authenticate(f.service.Username(f.owner.AccountID), issued.Token, devicecredential.ProtocolJellyfin, "198.51.100.7"); err == nil {
		t.Fatal("a token was accepted as a username-and-code credential")
	}
	plain := f.create("")
	if _, err := f.service.AuthenticateToken(ctx, plain.Code); err == nil {
		t.Fatal("a username-and-code credential was accepted as a token")
	}
}

func TestPairingCodesExpireAndWrongOnesSpendTheBudget(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	code, err := f.service.CreatePairingCode(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(15 * time.Minute)
	if _, err := f.service.RedeemPairingCode(ctx, code.Code, "198.51.100.7", player); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("expired code = %v", err)
	}
	fresh, err := f.service.CreatePairingCode(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	var throttled *devicecredential.Rejection
	for attempt := range 25 {
		_, err := f.service.RedeemPairingCode(ctx, "zzzz-zzzz-zzzz", "203.0.113.9", player)
		if errors.As(err, &throttled) && throttled.RetryAfter > 0 {
			// The per-source-and-username budget (10) applies first.
			if attempt != 10 {
				t.Fatalf("throttled after %d wrong codes, want 10", attempt)
			}
			break
		}
	}
	if throttled == nil || throttled.RetryAfter == 0 {
		t.Fatal("wrong pairing codes from one source were never throttled")
	}
	// The throttled source cannot redeem even the right code; another source can.
	if _, err := f.service.RedeemPairingCode(ctx, fresh.Code, "203.0.113.9", player); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("throttled source redeemed: %v", err)
	}
	if _, err := f.service.RedeemPairingCode(ctx, fresh.Code, "198.51.100.7", player); err != nil {
		t.Fatalf("another source = %v", err)
	}
}

func TestAnAccountHoldsFewLivePairingCodes(t *testing.T) {
	f := newPairedFixture(t)
	for range devicecredential.MaxLivePairingCodes {
		if _, err := f.service.CreatePairingCode(context.Background(), f.owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.service.CreatePairingCode(context.Background(), f.owner); !errors.Is(err, devicecredential.ErrPairingsBusy) {
		t.Fatalf("one more live code = %v", err)
	}
	forged := f.owner
	forged.AccountID = strings.Repeat("0", 64)
	if _, err := f.service.CreatePairingCode(context.Background(), forged); !errors.Is(err, devicecredential.ErrInvalid) {
		t.Fatalf("an owner whose account id does not match = %v", err)
	}
}

func TestQuickConnectIsApprovedByItsOwnerThenRedeemedOnce(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	started, err := f.service.InitiateQuickConnect(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(started.Code) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(started.Secret) ||
		!started.ExpiresAt.Equal(f.now.Add(10*time.Minute)) {
		t.Fatalf("started = %+v", started)
	}
	if approved, err := f.service.QuickConnectStatus(ctx, started.Secret); err != nil || approved {
		t.Fatalf("status before approval = %v %v", approved, err)
	}
	if _, err := f.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{}); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("redemption before approval = %v", err)
	}
	f.now = f.now.Add(2 * time.Minute)
	pairing, err := f.service.ApproveQuickConnect(ctx, f.owner, started.Code[:3]+" "+started.Code[3:])
	if err != nil || pairing.ID != started.PairingID || pairing.ClientName != "Infuse" {
		t.Fatalf("approve = %+v %v", pairing, err)
	}
	other := devicecredential.Owner{Issuer: "https://id.example", Subject: "someone-else",
		AccountID: devicecredential.OwnerAccountID("https://id.example", "someone-else")}
	if _, err := f.service.ApproveQuickConnect(ctx, other, started.Code); !errors.Is(err, devicecredential.ErrPairingNotFound) {
		t.Fatalf("a second approval = %v", err)
	}
	if approved, err := f.service.QuickConnectStatus(ctx, started.Secret); err != nil || !approved {
		t.Fatalf("status after approval = %v %v", approved, err)
	}
	f.now = f.now.Add(time.Minute)
	issued, err := f.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{ClientVersion: "8.2"})
	if err != nil {
		t.Fatal(err)
	}
	if issued.Owner != f.owner || issued.Credential.ClientName != "Infuse" || issued.Credential.ClientVersion != "8.2" ||
		issued.Credential.DeviceName != "Living room TV" || !issued.Credential.OwnerSeenAt.Equal(f.now.Add(-time.Minute)) {
		t.Fatalf("issued = %+v", issued.Credential)
	}
	if _, err := f.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{}); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("second redemption = %v", err)
	}
	if _, err := f.service.QuickConnectStatus(ctx, started.Secret); !errors.Is(err, devicecredential.ErrPairingNotFound) {
		t.Fatalf("status after redemption = %v", err)
	}
	if _, err := f.service.AuthenticateToken(ctx, issued.Token); err != nil {
		t.Fatal(err)
	}
	f.assertNotStored(issued.Token, started.Secret, f.owner.Subject, f.owner.Issuer)
	// The six-digit code is stored only as a keyed digest.
	for _, row := range f.rows() {
		if strings.Contains(row, `"`+started.Code+`"`) {
			t.Fatalf("a row holds the QuickConnect code: %s", row)
		}
	}
}

func TestQuickConnectPairingsLapse(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	started, err := f.service.InitiateQuickConnect(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	if _, err := f.service.ApproveQuickConnect(ctx, f.owner, started.Code); !errors.Is(err, devicecredential.ErrPairingNotFound) {
		t.Fatalf("approving a lapsed code = %v", err)
	}
	if _, err := f.service.QuickConnectStatus(ctx, started.Secret); !errors.Is(err, devicecredential.ErrPairingNotFound) {
		t.Fatalf("status of a lapsed pairing = %v", err)
	}
	// Approved but not redeemed in time.
	approvedLate, err := f.service.InitiateQuickConnect(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApproveQuickConnect(ctx, f.owner, approvedLate.Code); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	if _, err := f.service.RedeemQuickConnect(ctx, approvedLate.Secret, player); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatalf("redeeming a lapsed approval = %v", err)
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", strings.Repeat("g", 64)} {
		if _, err := f.service.ApproveQuickConnect(ctx, f.owner, bad); !errors.Is(err, devicecredential.ErrPairingNotFound) {
			t.Errorf("approve %q = %v", bad, err)
		}
		if _, err := f.service.QuickConnectStatus(ctx, bad); !errors.Is(err, devicecredential.ErrPairingNotFound) {
			t.Errorf("status %q = %v", bad, err)
		}
	}
}

func TestPairedTokensExpireWhenIdleAndFollowRevocationAndRevalidation(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	pair := func() devicecredential.IssuedToken {
		t.Helper()
		code, err := f.service.CreatePairingCode(ctx, f.owner)
		if err != nil {
			t.Fatal(err)
		}
		issued, err := f.service.RedeemPairingCode(ctx, code.Code, "198.51.100.7", player)
		if err != nil {
			t.Fatal(err)
		}
		return issued
	}
	reason := func(token string) string {
		t.Helper()
		_, err := f.service.AuthenticateToken(ctx, token)
		var rejection *devicecredential.Rejection
		if err == nil {
			return ""
		}
		if !errors.As(err, &rejection) {
			t.Fatalf("authentication failed with %v", err)
		}
		return rejection.Reason
	}

	// Use keeps an idle token alive; 90 days without use ends it.
	used := pair()
	idle := pair()
	for range 4 {
		f.now = f.now.Add(25 * 24 * time.Hour)
		// The owner keeps signing in, so only idleness matters here.
		f.service.ObserveOwner(ctx, f.owner, true)
		if got := reason(used.Token); got != "" {
			t.Fatalf("a token in use was refused: %s", got)
		}
	}
	if got := reason(idle.Token); got != devicecredential.UnusableExpired {
		t.Fatalf("an idle token = %q, want expired", got)
	}

	// Revocation by the owner applies on the next use.
	revoked := pair()
	if ok, err := f.service.Revoke(ctx, f.owner.AccountID, revoked.Credential.ID); err != nil || !ok {
		t.Fatalf("revoke = %v %v", ok, err)
	}
	if got := reason(revoked.Token); got != devicecredential.UnusableRevoked {
		t.Fatalf("a revoked token = %q", got)
	}

	// An owner not seen for the revalidation window: refused until the owner signs in again.
	stale := pair()
	f.now = f.now.Add(devicecredential.DefaultOwnerRevalidation + time.Hour)
	if got := reason(stale.Token); got != devicecredential.UnusableOwnerStale {
		t.Fatalf("an owner-stale token = %q", got)
	}
	f.service.ObserveOwner(ctx, f.owner, true)
	if got := reason(stale.Token); got != "" {
		t.Fatalf("after the owner signed in again = %q", got)
	}
	// The owner signing in without the user role revokes every device.
	f.now = f.now.Add(time.Hour)
	if revokedCount := f.service.ObserveOwner(ctx, f.owner, false); revokedCount < 1 {
		t.Fatalf("a disabled owner's sign-in revoked %d", revokedCount)
	}
	if got := reason(stale.Token); got != devicecredential.UnusableRevoked {
		t.Fatalf("after the owner lost the user role = %q", got)
	}
	// Garbage is a plain rejection, never an error.
	for _, bad := range []string{"", "x", strings.Repeat("Z", 64), used.Token + "00"} {
		if _, err := f.service.AuthenticateToken(ctx, bad); !errors.Is(err, devicecredential.ErrRejected) {
			t.Errorf("token %q = %v", bad, err)
		}
	}
}

func TestAdministratorsListAndRevokeAnyCredential(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	mine := f.create("")
	code, err := f.service.CreatePairingCode(ctx, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	paired, err := f.service.RedeemPairingCode(ctx, code.Code, "198.51.100.7", player)
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.service.ListAll(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %+v %v", all, err)
	}
	account, revoked, err := f.service.RevokeAny(ctx, strings.ToUpper(paired.Credential.ID))
	if err != nil || !revoked || account != f.owner.AccountID {
		t.Fatalf("revoke any = %q %v %v", account, revoked, err)
	}
	if _, err := f.service.AuthenticateToken(ctx, paired.Token); !errors.Is(err, devicecredential.ErrRejected) {
		t.Fatal("an administrator's revocation did not take effect at once")
	}
	all, _ = f.service.ListAll(ctx)
	if len(all) != 1 || all[0].ID != mine.Credential.ID {
		t.Fatalf("all after revoke = %+v", all)
	}
}

func TestClientFieldsAreCleanedNotRefused(t *testing.T) {
	f := newPairedFixture(t)
	ctx := context.Background()
	started, err := f.service.InitiateQuickConnect(ctx, devicecredential.Client{
		ClientName: "  Swift\x00fin  ", DeviceName: strings.Repeat("é", 150), DeviceID: "id\nwith\tcontrols"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApproveQuickConnect(ctx, f.owner, started.Code); err != nil {
		t.Fatal(err)
	}
	issued, err := f.service.RedeemQuickConnect(ctx, started.Secret, devicecredential.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if issued.Credential.ClientName != "Swiftfin" || len([]rune(issued.Credential.DeviceName)) != devicecredential.MaxDeviceNameLength ||
		issued.Credential.DeviceID != "idwithcontrols" {
		t.Fatalf("cleaned client = %+v", issued.Credential)
	}
	// No device name at all is allowed for a paired player.
	unnamed, err := f.service.InitiateQuickConnect(ctx, devicecredential.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApproveQuickConnect(ctx, f.owner, unnamed.Code); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.RedeemQuickConnect(ctx, unnamed.Secret, devicecredential.Client{}); err != nil {
		t.Fatalf("an unnamed player = %v", err)
	}
}
