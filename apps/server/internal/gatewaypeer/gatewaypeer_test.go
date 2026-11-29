package gatewaypeer

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestContainsMatchesOnlyTheConfiguredDirectPeer(t *testing.T) {
	set, err := Parse([]string{"10.20.0.5", "172.30.0.0/24", "fd00::/64"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for remote, want := range map[string]bool{
		"10.20.0.5:41000":          true,
		"[::ffff:10.20.0.5]:41000": true,
		"172.30.0.200:80":          true,
		"[fd00::1]:443":            true,
		"10.20.0.6:41000":          false,
		"172.30.1.1:80":            false,
		"[fd00:0:0:1::1]:443":      false,
		"":                         false,
		"not-an-address":           false,
	} {
		if got := set.Contains(remote); got != want {
			t.Errorf("Contains(%q) = %t, want %t", remote, got, want)
		}
	}
	var none *Set
	if none.Contains("10.20.0.5:1") {
		t.Fatal("a nil set matched")
	}
	empty, _ := Parse(nil, nil)
	if empty.Contains("10.20.0.5:1") {
		t.Fatal("an empty set matched")
	}
}

func TestNamesResolveLazilyAndRefresh(t *testing.T) {
	answers := []string{"172.18.0.4"}
	lookups := 0
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		lookups++
		if host != "velvet-web" {
			return nil, errors.New("unknown host")
		}
		var addresses []netip.Addr
		for _, answer := range answers {
			addresses = append(addresses, netip.MustParseAddr(answer))
		}
		return addresses, nil
	}
	set, err := Parse([]string{"Velvet-Web", "missing.internal"}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if lookups != 0 {
		t.Fatal("names were resolved before any request")
	}
	clock := time.Unix(1_000, 0)
	set.now = func() time.Time { return clock }
	if !set.Contains("172.18.0.4:5000") || set.Contains("172.18.0.9:5000") {
		t.Fatal("the resolved gateway name is not matched exactly")
	}
	resolved := lookups
	set.Contains("172.18.0.9:5000")
	if lookups != resolved {
		t.Fatal("names were resolved again within the refresh interval")
	}
	// The gateway container is recreated with another address.
	answers = []string{"172.18.0.9"}
	clock = clock.Add(refreshAfter)
	if !set.Contains("172.18.0.9:5000") || set.Contains("172.18.0.4:5000") {
		t.Fatal("a refreshed name did not follow the new address")
	}
}

// A failed or cancelled lookup keeps the addresses a name last resolved to;
// one that never resolved matches nothing. Lookups use their own bounded
// context, never a request's.
func TestFailedLookupsKeepThePreviousAddresses(t *testing.T) {
	fail := false
	var lookupContexts []context.Context
	resolve := func(ctx context.Context, _ string) ([]netip.Addr, error) {
		lookupContexts = append(lookupContexts, ctx)
		if fail {
			return nil, context.Canceled
		}
		return []netip.Addr{netip.MustParseAddr("172.18.0.4")}, nil
	}
	never, _ := Parse([]string{"velvet-web"}, func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("no such host")
	})
	if never.Contains("172.18.0.4:1") {
		t.Fatal("a name that never resolved matched")
	}

	set, _ := Parse([]string{"velvet-web"}, resolve)
	clock := time.Unix(1_000, 0)
	set.now = func() time.Time { return clock }
	if !set.Contains("172.18.0.4:1") {
		t.Fatal("the gateway name did not resolve")
	}
	fail = true
	clock = clock.Add(refreshAfter)
	if !set.Contains("172.18.0.4:1") {
		t.Fatal("a failed lookup dropped the gateway's last address")
	}
	for _, lookup := range lookupContexts {
		deadline, bounded := lookup.Deadline()
		if !bounded || time.Until(deadline) > lookupTimeout {
			t.Fatalf("lookup context is not bounded by %s", lookupTimeout)
		}
	}
}

func TestParseRejectsWhatIsNotAPeer(t *testing.T) {
	for _, entries := range [][]string{
		{"http://velvet-web"}, {"velvet web"}, {"-velvet"}, {"10.0.0.0/33"}, {strings.Repeat("a", 64)},
		make([]string, MaxEntries+1),
	} {
		if _, err := Parse(entries, nil); err == nil {
			t.Errorf("Parse(%q) accepted", entries)
		}
	}
}
