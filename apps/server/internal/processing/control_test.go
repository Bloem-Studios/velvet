package processing

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type policyStore struct {
	mutex  sync.Mutex
	policy storage.ProcessingPolicy
	err    error
	reads  atomic.Int64
}

func (store *policyStore) GetProcessingPolicy(context.Context) (storage.ProcessingPolicy, error) {
	store.reads.Add(1)
	store.mutex.Lock()
	defer store.mutex.Unlock()
	return store.policy, store.err
}

func (store *policyStore) set(policy storage.ProcessingPolicy, err error) {
	store.mutex.Lock()
	store.policy, store.err = policy, err
	store.mutex.Unlock()
}

func TestWaitNeverExceedsModeLimitUnderContention(t *testing.T) {
	control := New(&policyStore{policy: storage.ProcessingPolicy{Mode: "standard"}})
	var active, peak atomic.Int64
	var workers sync.WaitGroup
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 5 {
				release, err := control.Wait(context.Background(), Hashing, nil)
				if err != nil {
					t.Error(err)
					return
				}
				now := active.Add(1)
				for {
					seen := peak.Load()
					if now <= seen || peak.CompareAndSwap(seen, now) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				active.Add(-1)
				release()
				release() // idempotent
			}
		}()
	}
	workers.Wait()
	if peak.Load() > 4 || peak.Load() < 1 {
		t.Fatalf("peak concurrent slots = %d, want 1..4", peak.Load())
	}
	if control.inUse() != 0 {
		t.Fatalf("active slots after all releases = %d", control.inUse())
	}
}

func TestReleaseWakesWaiterWithoutPolling(t *testing.T) {
	control := New(&policyStore{policy: storage.ProcessingPolicy{Mode: "low"}})
	held, err := control.Wait(context.Background(), Hashing, nil)
	if err != nil {
		t.Fatal(err)
	}
	acquired := make(chan time.Time, 1)
	go func() {
		release, err := control.Wait(context.Background(), Hashing, nil)
		if err != nil {
			t.Error(err)
			return
		}
		acquired <- time.Now()
		release()
	}()
	time.Sleep(50 * time.Millisecond)
	released := time.Now()
	held()
	select {
	case at := <-acquired:
		if wait := at.Sub(released); wait > policyRefreshInterval/2 {
			t.Fatalf("waiter acquired %s after release; want a release notification, not the periodic retry", wait)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter never acquired the released slot")
	}
}

func TestPauseBlocksUnslottedWorkUntilExternalUnpause(t *testing.T) {
	store := &policyStore{policy: storage.ProcessingPolicy{Paused: true, Mode: "standard"}}
	control := New(store)
	reasons := make(chan string, 64)
	done := make(chan error, 1)
	go func() {
		release, err := control.Wait(context.Background(), Gate, func(reason string) {
			select {
			case reasons <- reason:
			default:
			}
		})
		if release != nil {
			release()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("paused admission returned early: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if reason := <-reasons; reason != "Background work is paused by an administrator." {
		t.Fatalf("paused reason = %q", reason)
	}
	// An edit written by another process reaches the waiter through the
	// periodic policy refresh.
	store.set(storage.ProcessingPolicy{Mode: "standard"}, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * policyRefreshInterval):
		t.Fatal("unpause was not observed within the refresh bound")
	}
}

func TestCancelledWaiterLeavesNoSlotAndPolicyFailureWaits(t *testing.T) {
	store := &policyStore{policy: storage.ProcessingPolicy{Mode: "low"}}
	control := New(store)
	held, err := control.Wait(context.Background(), Hashing, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := control.Wait(ctx, Hashing, nil)
		result <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled wait = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled waiter did not return")
	}
	held()
	if control.inUse() != 0 {
		t.Fatalf("cancelled waiter left %d active slots", control.inUse())
	}

	store.set(storage.ProcessingPolicy{}, errors.New("database unavailable"))
	time.Sleep(policyRefreshInterval + 10*time.Millisecond)
	reason := make(chan string, 1)
	failing, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if release, err := control.Wait(failing, Hashing, func(value string) {
		select {
		case reason <- value:
		default:
		}
	}); err == nil {
		release()
		t.Fatal("admission granted while the policy could not be read")
	}
	if got := <-reason; got != "Processing preferences could not be read. Background work is waiting." {
		t.Fatalf("policy failure reason = %q", got)
	}
}

func TestManyWaitersShareBoundedPolicyReads(t *testing.T) {
	store := &policyStore{policy: storage.ProcessingPolicy{Paused: true, Mode: "standard"}}
	control := New(store)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var waiters sync.WaitGroup
	for range 50 {
		waiters.Add(1)
		go func() {
			defer waiters.Done()
			_, _ = control.Wait(ctx, Hashing, nil)
		}()
	}
	waiters.Wait()
	// One shared read per refresh interval, plus the initial read.
	if reads := store.reads.Load(); reads > int64(time.Second/policyRefreshInterval)+2 {
		t.Fatalf("50 paused waiters read the policy %d times in one second", reads)
	}
}

// An idle waiter retries only when woken (here, by another waiter leaving) or
// when its refresh interval elapses; it never polls. The interval is driven by
// hand, so the test counts exact attempts instead of racing a clock (the
// one-second version raced its last timer against the deadline under load).
func TestIdleWaiterRetriesOnlyOnNotificationOrRefreshInterval(t *testing.T) {
	control := New(&policyStore{policy: storage.ProcessingPolicy{Paused: true, Mode: "standard"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// parked receives the channel that ends each wait, once the waiter has
	// failed an attempt and is about to block.
	parked := make(chan chan time.Time)
	control.refreshTimer = func(interval time.Duration) (<-chan time.Time, func()) {
		if interval != policyRefreshInterval {
			t.Errorf("idle waiter waits %v between retries, want %v", interval, policyRefreshInterval)
		}
		elapse := make(chan time.Time, 1)
		select {
		case parked <- elapse:
		case <-ctx.Done():
		}
		return elapse, func() {}
	}
	attempts := make(chan string, 16)
	done := make(chan error, 1)
	go func() {
		_, err := control.Wait(ctx, Hashing, func(reason string) { attempts <- reason })
		done <- err
	}()
	// attempt expects exactly one more failed attempt, then the waiter parked;
	// with quiet, it also expects no attempt while it stays parked.
	attempt := func(why string, quiet bool) chan time.Time {
		t.Helper()
		select {
		case reason := <-attempts:
			if reason != "Background work is paused by an administrator." {
				t.Fatalf("%s: waiting reason %q", why, reason)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the waiter did not retry", why)
		}
		var elapse chan time.Time
		select {
		case elapse = <-parked:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the waiter did not park", why)
		}
		if !quiet {
			return elapse
		}
		// Parked, it stays quiet. Nothing in the controller can wake it here,
		// so this window never fails correct code; it catches a waiter that
		// polls on its own clock (a 50ms poll would retry about twice).
		select {
		case reason := <-attempts:
			t.Fatalf("%s: retried while parked (%q)", why, reason)
		case <-time.After(100 * time.Millisecond):
		}
		return elapse
	}
	// The first attempt reads the policy into an empty cache, a change, which
	// wakes the waiters once: the second attempt follows at once.
	attempt("first attempt", false)
	elapse := attempt("woken by the first policy read", true)
	elapse <- time.Now()
	attempt("the refresh interval elapsed", true)
	// Another waiter leaving is a notification.
	gone, leave := context.WithCancel(context.Background())
	leave()
	if _, err := control.Wait(gone, Hashing, nil); err == nil {
		t.Fatal("a waiter with an ended context was admitted")
	}
	attempt("woken by a waiter leaving", true)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a paused waiter was admitted")
	}
	if extra := len(attempts); extra != 0 {
		t.Fatalf("%d attempts after the waiter's context ended", extra)
	}
}
