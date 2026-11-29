package jobs

import (
	"strconv"
	"testing"
	"time"
)

// One account queues at most SceneOpenLookupsPerAccount lookups a minute,
// the server at most SceneOpenLookupsPerMinute, and both recover in the next
// minute.
func TestSceneOpenLimiterBoundsLookupsPerAccountAndGlobally(t *testing.T) {
	limiter := &sceneOpenLimiter{}
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	for index := range SceneOpenLookupsPerAccount {
		if !limiter.take("a", now) {
			t.Fatalf("account a refused at lookup %d of %d", index+1, SceneOpenLookupsPerAccount)
		}
	}
	if limiter.take("a", now) || limiter.room("a", now) {
		t.Fatal("account a went past its per-minute limit")
	}
	if !limiter.room("b", now) || !limiter.take("b", now) {
		t.Fatal("account a's limit held back account b")
	}
	taken := SceneOpenLookupsPerAccount + 1
	for account := 0; taken < SceneOpenLookupsPerMinute; account++ {
		if !limiter.take("other-"+strconv.Itoa(account), now) {
			t.Fatalf("refused at %d of the global %d", taken+1, SceneOpenLookupsPerMinute)
		}
		taken++
	}
	if limiter.take("fresh", now) || limiter.room("fresh", now) {
		t.Fatal("the server went past its global per-minute limit")
	}
	later := now.Add(time.Minute)
	if !limiter.take("a", later) || !limiter.take("fresh", later) {
		t.Fatal("the limits did not recover in the next minute")
	}
}

// An account holds at most SceneOpenAccountLimit places, reserved or bound
// to lookups; a finished lookup or a released reservation frees its place,
// and other accounts are unaffected.
func TestSceneOpenLimiterCapsLookupsInFlightPerAccount(t *testing.T) {
	limiter := &sceneOpenLimiter{}
	var pending *sceneOpenReservation
	for index := range SceneOpenAccountLimit {
		reservation, ok := limiter.reserve("a")
		if !ok {
			t.Fatalf("account a refused at lookup %d of %d", index+1, SceneOpenAccountLimit)
		}
		if index == 0 {
			pending = reservation // still reserved, not yet bound
			continue
		}
		reservation.bind("job-" + strconv.Itoa(index))
	}
	if _, ok := limiter.reserve("a"); ok || limiter.accountRoom("a") {
		t.Fatal("account a went past its cap")
	}
	if _, ok := limiter.reserve("b"); !ok {
		t.Fatal("account a's cap held back account b")
	}
	limiter.finished("unknown-job")
	if limiter.accountRoom("a") {
		t.Fatal("an unknown job freed account a's place")
	}
	pending.release()
	pending.release() // idempotent
	if _, ok := limiter.reserve("a"); !ok {
		t.Fatal("a released reservation did not free its place")
	}
	limiter.finished("job-1")
	if !limiter.accountRoom("a") {
		t.Fatal("a finished lookup did not free its place")
	}
}

// A take refunded after another open rolled the window into a new minute
// goes back to nothing: the new window's counters stay as they are.
func TestSceneOpenLimiterNeverRefundsIntoTheNextWindow(t *testing.T) {
	limiter := &sceneOpenLimiter{}
	before := time.Date(2026, 11, 13, 9, 0, 59, 0, time.UTC)
	window, ok := limiter.takeIn("a", before)
	if !ok {
		t.Fatal("refused within the budget")
	}
	after := before.Add(61 * time.Second) // past the window: a new one
	if _, ok := limiter.takeIn("b", after); !ok {
		t.Fatal("refused in the new window")
	}
	limiter.giveBack("a", window)
	if limiter.global != 1 || limiter.perAccount["b"] != 1 || limiter.perAccount["a"] != 0 {
		t.Fatalf("the refund changed the new window: global %d, a %d, b %d",
			limiter.global, limiter.perAccount["a"], limiter.perAccount["b"])
	}
}

// A take spent on an attempt that queued nothing goes back within its window.
func TestSceneOpenLimiterGivesBackAnUnusedTake(t *testing.T) {
	limiter := &sceneOpenLimiter{}
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	for range SceneOpenLookupsPerAccount {
		if !limiter.take("a", now) {
			t.Fatal("refused within the budget")
		}
	}
	if limiter.take("a", now) {
		t.Fatal("went past the budget")
	}
	limiter.giveBack("a", now)
	if !limiter.take("a", now) {
		t.Fatal("a given-back take was not available again")
	}
}

// A scene is checked once per sceneOpenRecheck, unless the check is
// forgotten after it queued nothing.
func TestSceneOpenLimiterChecksASceneOncePerWindow(t *testing.T) {
	limiter := &sceneOpenLimiter{}
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	if !limiter.claimScene("scene", now) {
		t.Fatal("first open was not checked")
	}
	if limiter.claimScene("scene", now.Add(sceneOpenRecheck-time.Second)) {
		t.Fatal("a repeated open within the window was checked again")
	}
	if !limiter.claimScene("scene", now.Add(sceneOpenRecheck)) {
		t.Fatal("an open after the window was not checked")
	}
	limiter.forgetScene("scene")
	if !limiter.claimScene("scene", now.Add(sceneOpenRecheck)) {
		t.Fatal("a forgotten scene was not checked again")
	}
}
