package activity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func personDetail(t *testing.T, store *Store, accountDigest string) PersonDetail {
	t.Helper()
	got, err := store.PersonDetail(context.Background(), accountDigest)
	if err != nil {
		t.Fatalf("PersonDetail(%s): %v", accountDigest, err)
	}
	return got
}

// seenString renders a grouped device or address as
// "key:plays first..last" with times as offsets from t0.
func seenString(key string, plays int, first, last time.Time) string {
	return fmt.Sprintf("%s:%d %s..%s", key, plays, first.Sub(t0), last.Sub(t0))
}

func TestPersonDetailTotalsRecentDevicesAddresses(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: digest("a"), DisplayName: "Ada Lovelace",
		Email: "ada@example.com"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	// 22 viewings an hour apart. Devices: Firefox for 0–9, Safari for 10–20,
	// none known for 21. Addresses: an IPv4 for i%3 == 0, an IPv6 /64 for
	// i%3 == 1, none known for i%3 == 2.
	for i := range 22 {
		v := viewing{account: digest("a"), start: t0.Add(time.Duration(i) * time.Hour),
			last: t0.Add(time.Duration(i)*time.Hour + 30*time.Minute), watched: int64(1000 * (i + 1)),
			completed: i%4 == 0}
		if i%2 == 0 {
			v.duration = 100_000
		}
		switch {
		case i < 10:
			v.device = "Firefox on Linux"
		case i < 21:
			v.device = "Safari on iOS"
		}
		switch i % 3 {
		case 0:
			v.ip = "203.0.113.9"
		case 1:
			v.ip = "2001:db8:1::/64"
		}
		insertViewings(t, store, v)
	}
	// A viewing 300 days ago still counts: totals cover the whole retained log.
	old := t0.AddDate(0, 0, -300)
	insertViewings(t, store,
		viewing{account: digest("a"), start: old, watched: 5000, duration: 100_000, completed: true,
			device: "Firefox on Linux", ip: "198.51.100.7"},
		// Someone else's viewings, newer than all of a's, never show.
		viewing{account: digest("b"), start: t0.Add(30 * time.Hour), watched: 1_000_000, duration: 100_000,
			completed: true, device: "Chrome on Windows", ip: "192.0.2.1"},
		viewing{account: digest("b"), start: t0.Add(31 * time.Hour), watched: 1_000_000,
			device: "Firefox on Linux", ip: "203.0.113.9"},
	)

	got := personDetail(t, store, digest("a"))
	if got.AccountDigest != digest("a") || got.DisplayName != "Ada Lovelace" || got.Email != "ada@example.com" {
		t.Fatalf("identity = %q %q %q", got.AccountDigest, got.DisplayName, got.Email)
	}
	if got.Plays != 23 || got.WatchedMS != 1000*253+5000 {
		t.Fatalf("plays/watched = %d/%d, want 23/%d", got.Plays, got.WatchedMS, 1000*253+5000)
	}
	// Completed (i%4 == 0: six, plus the old one) ÷ viewings with a duration
	// (even i: eleven, plus the old one).
	if got.CompletionRate != 7.0/12.0 {
		t.Fatalf("completion rate = %v, want 7/12", got.CompletionRate)
	}
	if got.FirstPlayedAt == nil || !got.FirstPlayedAt.Equal(old) || got.FirstPlayedAt.Location() != time.UTC {
		t.Fatalf("first played = %v, want %v (UTC)", got.FirstPlayedAt, old)
	}
	if want := t0.Add(21*time.Hour + 30*time.Minute); got.LastPlayedAt == nil || !got.LastPlayedAt.Equal(want) {
		t.Fatalf("last played = %v, want %v", got.LastPlayedAt, want)
	}

	// Recent: the last 20 viewings, newest first, i = 21 down to 2.
	if len(got.Recent) != 20 {
		t.Fatalf("recent has %d viewings, want 20", len(got.Recent))
	}
	for n, entry := range got.Recent {
		if want := t0.Add(time.Duration(21-n) * time.Hour); !entry.StartedAt.Equal(want) ||
			entry.AccountDigest != digest("a") || entry.DisplayName != "Ada Lovelace" {
			t.Fatalf("recent[%d] = %+v, want a's viewing started %v", n, entry, want)
		}
	}

	// Devices and addresses: grouped, most recently seen first; viewings
	// without a known one are not listed.
	var devices, addresses []string
	for _, device := range got.Devices {
		devices = append(devices, seenString(device.Label, device.Plays, device.FirstSeen, device.LastSeen))
	}
	for _, address := range got.Addresses {
		addresses = append(addresses, seenString(address.IP, address.Plays, address.FirstSeen, address.LastSeen))
	}
	wantDevices := []string{
		seenString("Safari on iOS", 11, t0.Add(10*time.Hour), t0.Add(20*time.Hour+30*time.Minute)),
		seenString("Firefox on Linux", 11, old, t0.Add(9*time.Hour+30*time.Minute)),
	}
	wantAddresses := []string{
		seenString("203.0.113.9", 8, t0, t0.Add(21*time.Hour+30*time.Minute)),
		seenString("2001:db8:1::/64", 7, t0.Add(time.Hour), t0.Add(19*time.Hour+30*time.Minute)),
		seenString("198.51.100.7", 1, old, old),
	}
	if strings.Join(devices, " | ") != strings.Join(wantDevices, " | ") {
		t.Fatalf("devices\n got %s\nwant %s", strings.Join(devices, " | "), strings.Join(wantDevices, " | "))
	}
	if strings.Join(addresses, " | ") != strings.Join(wantAddresses, " | ") {
		t.Fatalf("addresses\n got %s\nwant %s", strings.Join(addresses, " | "),
			strings.Join(wantAddresses, " | "))
	}
	for _, device := range got.Devices {
		if device.FirstSeen.Location() != time.UTC || device.LastSeen.Location() != time.UTC {
			t.Fatalf("device times not UTC: %+v", device)
		}
	}
	if len(got.Live) != 0 {
		t.Fatalf("live = %+v, want none", got.Live)
	}
}

func TestPersonDetailLiveOnlyOwnSessions(t *testing.T) {
	ctx := context.Background()
	f := newLiveFixture(t, "Films", "The Long Night", "Short Day")
	own := f.session(t, digest("a"), 0, "started", "progress")
	other := f.session(t, digest("b"), 1, "started", "progress")
	stale := f.session(t, digest("a"), 1, "started", "progress")
	f.setUpstream(t, stale.ID, "activity_occurred_at", rfc3339(f.now.Add(-5*time.Minute)))
	for _, profile := range []Profile{
		{AccountDigest: digest("a"), DisplayName: "Ada Lovelace", Email: "ada@example.com"},
		{AccountDigest: digest("b"), DisplayName: "Bea", Email: "bea@example.com"},
	} {
		if err := f.store.UpsertProfile(ctx, profile); err != nil {
			t.Fatalf("UpsertProfile: %v", err)
		}
	}
	if err := f.store.RecordSessionStart(ctx, SessionStart{SessionID: own.ID, AccountDigest: digest("a"),
		LibraryID: f.library.ID, SceneID: f.scenes[0].scene.ID, ClientIP: "203.0.113.9",
		UserAgent: firefoxLinux, Intent: "direct", Executor: "none"}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}

	// Now Playing lists both; the person lists only their own, as Now
	// Playing shows it.
	all, err := f.store.ListLive(ctx)
	if err != nil {
		t.Fatalf("ListLive: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("live = %v, want 2", liveIDs(all))
	}
	got := personDetail(t, f.store, digest("a"))
	if ids := liveIDs(got.Live); len(ids) != 1 || ids[0] != own.ID {
		t.Fatalf("a's live = %v, want [%s] (not b's %s, not stale %s)", ids, own.ID, other.ID, stale.ID)
	}
	for _, session := range all {
		if session.SessionID == own.ID && session != got.Live[0] {
			t.Fatalf("person live session\n got %+v\nwant %+v", got.Live[0], session)
		}
	}
	if live := got.Live[0]; live.DisplayName != "Ada Lovelace" || live.ClientIP != "203.0.113.9" ||
		live.SceneTitle != "The Long Night" || live.LibraryName != "Films" {
		t.Fatalf("a's live session = %+v", live)
	}
	got = personDetail(t, f.store, digest("b"))
	if ids := liveIDs(got.Live); len(ids) != 1 || ids[0] != other.ID {
		t.Fatalf("b's live = %v, want [%s]", ids, other.ID)
	}
}

func TestPersonDetailWithoutProfile(t *testing.T) {
	store := newTestStore(t)
	insertViewings(t, store, viewing{account: digest("b"), start: t0, last: t0.Add(time.Hour), watched: 60_000,
		duration: 120_000, device: "Firefox on Linux", ip: "203.0.113.9"})

	got := personDetail(t, store, digest("b"))
	if got.AccountDigest != digest("b") || got.DisplayName != "" || got.Email != "" {
		t.Fatalf("identity = %q %q %q, want the digest and empty names", got.AccountDigest, got.DisplayName,
			got.Email)
	}
	if got.Plays != 1 || got.WatchedMS != 60_000 || got.CompletionRate != 0 {
		t.Fatalf("totals = %d/%d/%v, want 1/60000/0", got.Plays, got.WatchedMS, got.CompletionRate)
	}
	if got.FirstPlayedAt == nil || !got.FirstPlayedAt.Equal(t0) || got.LastPlayedAt == nil ||
		!got.LastPlayedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("first/last played = %v/%v", got.FirstPlayedAt, got.LastPlayedAt)
	}
	if len(got.Recent) != 1 || got.Recent[0].DisplayName != "" || got.Recent[0].DeviceLabel != "Firefox on Linux" {
		t.Fatalf("recent = %+v", got.Recent)
	}
	if len(got.Devices) != 1 || got.Devices[0].Label != "Firefox on Linux" || got.Devices[0].Plays != 1 ||
		len(got.Addresses) != 1 || got.Addresses[0].IP != "203.0.113.9" {
		t.Fatalf("devices/addresses = %+v / %+v", got.Devices, got.Addresses)
	}
	if got.Live == nil {
		t.Fatalf("live is nil, want an empty list")
	}
}

func TestPersonDetailNotFound(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: digest("a"), DisplayName: "Ada"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	insertViewings(t, store, viewing{account: digest("b"), start: t0, watched: 1000})

	if _, err := store.PersonDetail(ctx, digest("c")); !errors.Is(err, ErrPersonNotFound) {
		t.Fatalf("unknown digest: err = %v, want ErrPersonNotFound", err)
	}

	// A profile without viewings is a person: zeros, no times, empty lists.
	got := personDetail(t, store, digest("a"))
	if got.DisplayName != "Ada" || got.Plays != 0 || got.WatchedMS != 0 || got.CompletionRate != 0 ||
		got.FirstPlayedAt != nil || got.LastPlayedAt != nil {
		t.Fatalf("profile only = %+v", got)
	}
	if got.Live == nil || got.Recent == nil || got.Devices == nil || got.Addresses == nil ||
		len(got.Live)+len(got.Recent)+len(got.Devices)+len(got.Addresses) != 0 {
		t.Fatalf("profile only lists = %+v", got)
	}
}

func TestPersonDetailCapsDevicesAndAddressesAtMostRecent(t *testing.T) {
	store := newTestStore(t)
	var vs []viewing
	for i := 0; i < personSeenLimit+3; i++ {
		start := t0.Add(time.Duration(i) * time.Hour)
		vs = append(vs, viewing{account: digest("c"), start: start, last: start.Add(time.Minute), watched: 60_000,
			duration: 120_000, device: fmt.Sprintf("Device %02d", i), ip: fmt.Sprintf("203.0.113.%d", i+1)})
	}
	insertViewings(t, store, vs...)
	got := personDetail(t, store, digest("c"))
	if got.Plays != personSeenLimit+3 {
		t.Fatalf("plays = %d, want every viewing counted", got.Plays)
	}
	if len(got.Devices) != personSeenLimit || len(got.Addresses) != personSeenLimit {
		t.Fatalf("devices/addresses = %d/%d, want %d each", len(got.Devices), len(got.Addresses), personSeenLimit)
	}
	newest := fmt.Sprintf("Device %02d", personSeenLimit+2)
	if got.Devices[0].Label != newest || got.Addresses[0].IP != fmt.Sprintf("203.0.113.%d", personSeenLimit+3) {
		t.Fatalf("first device/address = %q/%q, want the most recently seen", got.Devices[0].Label, got.Addresses[0].IP)
	}
	for _, d := range got.Devices {
		if d.Label == "Device 00" {
			t.Fatal("the oldest device is still listed")
		}
	}
}
