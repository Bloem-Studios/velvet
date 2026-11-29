package jobs

import (
	"errors"
	"sync"
	"time"
)

// New clip thumbnails are bounded: any catalog reader
// can name any moment of any scene, and each new moment is a new frame grab
// and a new stored file. So an account may make ClipThumbnailAccountLimit
// new ones per ClipThumbnailWindow, shared by all its credentials and its
// browser session, and the whole server ClipThumbnailServerLimit.
//
// Only a request that actually queues work is counted: a thumbnail that is
// ready, queued or running is served whoever asks and counts against
// nothing, and a request that finds another one made it meanwhile gives its
// place back. A place is taken before the work is requested and given back
// if none was queued, so concurrent requests can never pass a full window
// together; at worst a burst is refused while another's place is still held.
//
// The ledger is held in memory and names no moment, scene or clip, only how
// many each account made and when: a restart forgets it, and the bounds
// apply again from there.
const (
	ClipThumbnailWindow = 10 * time.Minute
	// ClipThumbnailAccountLimit is a long clip list scrolled through more
	// than once in the window; the list loads only the rows in view.
	ClipThumbnailAccountLimit = 120
	// ClipThumbnailServerLimit is five accounts at their full bound at once.
	// One interactive frame grab takes around a second, so the interactive
	// lane makes about this many in the window anyway: the cap bites only
	// when many accounts ask for new moments together, which a person
	// browsing never does, and keeps that from queueing without end.
	ClipThumbnailServerLimit = 5 * ClipThumbnailAccountLimit
	// clipThumbnailAccountsKept bounds the accounts whose windows the ledger
	// keeps; beyond it the least recently active is forgotten.
	clipThumbnailAccountsKept = 10_000
)

// ErrClipThumbnailQuota refuses a new clip thumbnail beyond its bounds; the
// error is a *ClipThumbnailQuotaError saying when to ask again.
var ErrClipThumbnailQuota = errors.New("clip thumbnail request quota exceeded")

// ClipThumbnailQuotaError is ErrClipThumbnailQuota with the time until a
// place in the window that refused it frees up.
type ClipThumbnailQuotaError struct{ RetryAfter time.Duration }

func (err *ClipThumbnailQuotaError) Error() string { return ErrClipThumbnailQuota.Error() }
func (err *ClipThumbnailQuotaError) Unwrap() error { return ErrClipThumbnailQuota }

type clipThumbnailLedger struct {
	mu       sync.Mutex
	accounts map[string][]time.Time
	server   []time.Time
}

// reserve takes a place for account at now in its window and the server's,
// and returns release to give both back. When either window is full it takes
// nothing and returns how long until the earliest place frees in each full
// one.
func (ledger *clipThumbnailLedger) reserve(account string, now time.Time) (release func(), retryAfter time.Duration, ok bool) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.accounts == nil {
		ledger.accounts = make(map[string][]time.Time)
	}
	accountWindow := keepWithin(ledger.accounts[account], now)
	ledger.server = keepWithin(ledger.server, now)
	if len(accountWindow) >= ClipThumbnailAccountLimit {
		retryAfter = max(retryAfter, ClipThumbnailWindow-now.Sub(accountWindow[0]))
	}
	if len(ledger.server) >= ClipThumbnailServerLimit {
		retryAfter = max(retryAfter, ClipThumbnailWindow-now.Sub(ledger.server[0]))
	}
	if retryAfter > 0 {
		if len(accountWindow) == 0 {
			delete(ledger.accounts, account)
		} else {
			ledger.accounts[account] = accountWindow
		}
		return nil, retryAfter, false
	}
	ledger.accounts[account] = append(accountWindow, now)
	ledger.server = append(ledger.server, now)
	if len(ledger.accounts) > clipThumbnailAccountsKept {
		ledger.evictLeastRecentLocked(account)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			ledger.mu.Lock()
			defer ledger.mu.Unlock()
			if window := withoutOne(ledger.accounts[account], now); len(window) == 0 {
				delete(ledger.accounts, account)
			} else {
				ledger.accounts[account] = window
			}
			ledger.server = withoutOne(ledger.server, now)
		})
	}, 0, true
}

// evictLeastRecentLocked forgets the account whose last request is the
// oldest, never keep.
func (ledger *clipThumbnailLedger) evictLeastRecentLocked(keep string) {
	oldest, oldestAt := "", time.Time{}
	for account, times := range ledger.accounts {
		if account == keep || len(times) == 0 {
			continue
		}
		if last := times[len(times)-1]; oldest == "" || last.Before(oldestAt) {
			oldest, oldestAt = account, last
		}
	}
	if oldest != "" {
		delete(ledger.accounts, oldest)
	}
}

// keepWithin is times without those a window or more before now. Times are
// kept in the order they were taken, so the first is the earliest.
func keepWithin(times []time.Time, now time.Time) []time.Time {
	kept := times[:0]
	for _, at := range times {
		if now.Sub(at) < ClipThumbnailWindow {
			kept = append(kept, at)
		}
	}
	return kept
}

// withoutOne is times with one entry equal to at removed; any equal entry is
// the same place in the window.
func withoutOne(times []time.Time, at time.Time) []time.Time {
	for index, value := range times {
		if value.Equal(at) {
			return append(times[:index], times[index+1:]...)
		}
	}
	return times
}
