package problemreports

import (
	"sync"
	"time"
)

// ErrorRingCapacity is how many recent error responses the ring keeps.
const ErrorRingCapacity = 2000

// ServerError is one error response Core sent: ids and codes only, never a
// path, body, title or token. RequestID is Core's own diagnostic id for the
// request (Velvet-Diagnostic-ID), never the X-Request-ID a client chose.
type ServerError struct {
	RequestID   string    `json:"requestId"`
	Route       string    `json:"route"`
	Status      int       `json:"status"`
	Code        string    `json:"code,omitempty"`
	At          time.Time `json:"at"`
	OwnerDigest string    `json:"-"`
}

// ErrorRing is a fixed-size, in-memory ring of recent error responses, so a
// problem report can carry the server's side of the client's errors. It is
// lost on restart. A nil ring records and finds nothing.
type ErrorRing struct {
	mu      sync.Mutex
	entries [ErrorRingCapacity]ServerError
	next    int
	size    int
}

// NewErrorRing returns an empty ring.
func NewErrorRing() *ErrorRing { return &ErrorRing{} }

// Record keeps entry, replacing the oldest once the ring is full.
func (ring *ErrorRing) Record(entry ServerError) {
	if ring == nil {
		return
	}
	ring.mu.Lock()
	defer ring.mu.Unlock()
	ring.entries[ring.next] = entry
	ring.next = (ring.next + 1) % ErrorRingCapacity
	ring.size = min(ring.size+1, ErrorRingCapacity)
}

// maxMatchedServerErrors bounds what one report carries from the ring.
const maxMatchedServerErrors = 100

// IssuedTo is the request ids the ring holds for ownerDigest's error
// answers: Core's own diagnostic ids, so a request id a report names is kept
// only when Core issued it to that sender.
func (ring *ErrorRing) IssuedTo(ownerDigest string) map[string]bool {
	issued := map[string]bool{}
	if ring == nil || ownerDigest == "" {
		return issued
	}
	ring.mu.Lock()
	defer ring.mu.Unlock()
	for offset := 1; offset <= ring.size; offset++ {
		entry := ring.entries[(ring.next-offset+ErrorRingCapacity)%ErrorRingCapacity]
		if entry.OwnerDigest == ownerDigest && entry.RequestID != "" {
			issued[entry.RequestID] = true
		}
	}
	return issued
}

// Matching returns, newest first, the owner's errors since since and the
// owner's errors whose request id is in requestIDs (the client's own errors
// name them, however old). Only ownerDigest's errors ever match: a request id
// never pulls another account's error into a report.
func (ring *ErrorRing) Matching(ownerDigest string, since time.Time, requestIDs []string) []ServerError {
	if ring == nil || ownerDigest == "" {
		return nil
	}
	wanted := make(map[string]bool, len(requestIDs))
	for _, id := range requestIDs {
		wanted[id] = true
	}
	ring.mu.Lock()
	defer ring.mu.Unlock()
	var matched []ServerError
	for offset := 1; offset <= ring.size && len(matched) < maxMatchedServerErrors; offset++ {
		entry := ring.entries[(ring.next-offset+ErrorRingCapacity)%ErrorRingCapacity]
		if entry.OwnerDigest != ownerDigest {
			continue
		}
		if wanted[entry.RequestID] || !entry.At.Before(since) {
			matched = append(matched, entry)
		}
	}
	return matched
}
