package devicecredential

import (
	"container/list"
	"sync"
	"time"
)

// Failure budgets for credential guesses, after the gateway's own throttle
// (which keeps applying in front of Core). Only guesses that match no stored
// credential count: a revoked or expired device that keeps retrying proves it
// holds a real code, and must not lock out the other players behind the same
// home address.
//
//   - per source address: a source spraying guesses is refused;
//   - per username and source: a source failing for one username is refused,
//     while the owner's players elsewhere keep working;
//   - per username, once failures come from many sources: a distributed
//     guess against one username. This never refuses a valid credential;
//     only wrong guesses are answered as throttled.
const (
	throttleWindow           = 15 * time.Minute
	maxFailuresPerSource     = 20
	maxFailuresPerClient     = 10
	maxFailuresPerUsername   = 50
	minSourcesPerUsername    = 5
	maxThrottleEntries       = 10_000
	maxSourcesPerUsernameRow = minSourcesPerUsername
)

// Throttle scopes, also used in audit targets.
const (
	ScopeSource   = "source"
	ScopeClient   = "client"
	ScopeUsername = "username"
)

// Burst reports that a failure budget was exhausted for the first time in its
// window. Key is an opaque digest, never a username or address.
type Burst struct {
	Scope    string
	Key      string
	Failures int
}

type throttleEntry struct {
	key         string
	scope       string
	limit       int
	windowStart time.Time
	failures    int
	sources     map[string]struct{}
	reported    bool
	element     *list.Element
}

type throttle struct {
	mu      sync.Mutex
	entries map[string]*throttleEntry
	order   *list.List
}

func newThrottle() *throttle {
	return &throttle{entries: map[string]*throttleEntry{}, order: list.New()}
}

type throttleSubject struct {
	source   string // opaque digest of the source address
	username string // opaque digest of the username
}

func (subject throttleSubject) keys() []throttleEntry {
	return []throttleEntry{
		{key: "s:" + subject.source, scope: ScopeSource, limit: maxFailuresPerSource},
		{key: "c:" + subject.username + ":" + subject.source, scope: ScopeClient, limit: maxFailuresPerClient},
		{key: "u:" + subject.username, scope: ScopeUsername, limit: maxFailuresPerUsername},
	}
}

func (entry *throttleEntry) over() bool {
	return entry.failures >= entry.limit && (entry.scope != ScopeUsername || len(entry.sources) >= minSourcesPerUsername)
}

// check reports whether the subject is blocked, by which scope, and how long
// until its window ends.
func (t *throttle) check(subject throttleSubject, now time.Time) (blocked bool, scope string, retryAfter time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, candidate := range subject.keys() {
		entry := t.live(candidate.key, now)
		if entry == nil || !entry.over() {
			continue
		}
		wait := entry.windowStart.Add(throttleWindow).Sub(now)
		// A client-wide block wins over a username-wide one: it refuses outright.
		if !blocked || scope == ScopeUsername && entry.scope != ScopeUsername {
			blocked, scope, retryAfter = true, entry.scope, wait
		}
	}
	return blocked, scope, retryAfter
}

// fail records a wrong guess and returns the budgets it exhausted for the
// first time in their window.
func (t *throttle) fail(subject throttleSubject, now time.Time) []Burst {
	t.mu.Lock()
	defer t.mu.Unlock()
	var bursts []Burst
	for _, candidate := range subject.keys() {
		entry := t.live(candidate.key, now)
		if entry == nil {
			entry = &throttleEntry{key: candidate.key, scope: candidate.scope, limit: candidate.limit,
				windowStart: now, sources: map[string]struct{}{}}
			entry.element = t.order.PushBack(entry)
			t.entries[candidate.key] = entry
			for len(t.entries) > maxThrottleEntries {
				oldest := t.order.Front().Value.(*throttleEntry)
				t.order.Remove(oldest.element)
				delete(t.entries, oldest.key)
			}
		} else {
			t.order.MoveToBack(entry.element)
		}
		entry.failures++
		if entry.scope == ScopeUsername && len(entry.sources) < maxSourcesPerUsernameRow {
			entry.sources[subject.source] = struct{}{}
		}
		if entry.over() && !entry.reported {
			entry.reported = true
			key := subject.source
			if entry.scope != ScopeSource {
				key = subject.username
			}
			bursts = append(bursts, Burst{Scope: entry.scope, Key: key, Failures: entry.failures})
		}
	}
	return bursts
}

func (t *throttle) live(key string, now time.Time) *throttleEntry {
	entry := t.entries[key]
	if entry == nil {
		return nil
	}
	if now.Sub(entry.windowStart) >= throttleWindow {
		t.order.Remove(entry.element)
		delete(t.entries, key)
		return nil
	}
	return entry
}
