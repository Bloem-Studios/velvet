package jobs

import (
	"fmt"
	"testing"
	"time"
)

// accountCount is how many places account holds in its window now.
func (ledger *clipThumbnailLedger) accountCount(account string) int {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	return len(keepWithin(ledger.accounts[account], time.Now()))
}

// A full window refuses with the time until its earliest
// place frees, a given-back place is free again at once, and a place frees a
// window after it was taken.
func TestClipThumbnailLedgerWindows(t *testing.T) {
	var ledger clipThumbnailLedger
	start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	var last func()
	for index := range ClipThumbnailAccountLimit {
		release, _, ok := ledger.reserve("account:a", start.Add(time.Duration(index)*time.Second))
		if !ok {
			t.Fatalf("place %d refused", index)
		}
		last = release
	}
	at := start.Add(5 * time.Minute)
	if _, retryAfter, ok := ledger.reserve("account:a", at); ok || retryAfter != 5*time.Minute {
		t.Fatalf("full account window = %t, retry after %s; want refused, 5m", ok, retryAfter)
	}
	if _, _, ok := ledger.reserve("account:b", at); !ok {
		t.Fatal("another account was refused")
	}
	last()
	last() // giving back twice gives back one place
	release, _, ok := ledger.reserve("account:a", at)
	if !ok {
		t.Fatal("a given-back place was not free")
	}
	release()
	if got := len(ledger.accounts["account:a"]); got != ClipThumbnailAccountLimit-1 {
		t.Fatalf("account holds %d places, want %d", got, ClipThumbnailAccountLimit-1)
	}
	if got := len(ledger.server); got != ClipThumbnailAccountLimit {
		t.Fatalf("server holds %d places, want %d", got, ClipThumbnailAccountLimit)
	}
	if _, _, ok := ledger.reserve("account:a", start.Add(ClipThumbnailWindow)); !ok {
		t.Fatal("the earliest place did not free a window after it was taken")
	}
}

// The server's window is shared by every account, and a refusal names when
// its earliest place frees.
func TestClipThumbnailLedgerServerWindow(t *testing.T) {
	var ledger clipThumbnailLedger
	start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for index := range ClipThumbnailServerLimit {
		if _, _, ok := ledger.reserve(fmt.Sprintf("account:%d", index), start.Add(time.Duration(index)*time.Millisecond)); !ok {
			t.Fatalf("place %d refused", index)
		}
	}
	at := start.Add(time.Minute)
	_, retryAfter, ok := ledger.reserve("account:new", at)
	if ok || retryAfter != ClipThumbnailWindow-time.Minute {
		t.Fatalf("full server window = %t, retry after %s; want refused, %s", ok, retryAfter,
			ClipThumbnailWindow-time.Minute)
	}
	if _, found := ledger.accounts["account:new"]; found {
		t.Fatal("a refused account kept an empty window")
	}
}

// The ledger keeps at most clipThumbnailAccountsKept accounts, forgetting the
// least recently active, never the one asking.
func TestClipThumbnailLedgerForgetsTheLeastRecentAccount(t *testing.T) {
	var ledger clipThumbnailLedger
	start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ledger.accounts = make(map[string][]time.Time, clipThumbnailAccountsKept)
	for index := range clipThumbnailAccountsKept {
		ledger.accounts[fmt.Sprintf("account:%d", index)] = []time.Time{start.Add(time.Duration(index+1) * time.Millisecond)}
	}
	if _, _, ok := ledger.reserve("account:new", start.Add(time.Minute)); !ok {
		t.Fatal("the new account was refused")
	}
	if len(ledger.accounts) != clipThumbnailAccountsKept {
		t.Fatalf("ledger keeps %d accounts, want %d", len(ledger.accounts), clipThumbnailAccountsKept)
	}
	if _, found := ledger.accounts["account:0"]; found {
		t.Fatal("the least recent account was kept")
	}
	if _, found := ledger.accounts["account:new"]; !found {
		t.Fatal("the asking account was forgotten")
	}
}
