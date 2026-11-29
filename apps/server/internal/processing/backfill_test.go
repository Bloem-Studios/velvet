package processing

import (
	"context"
	"testing"
	"time"
)

// TestBackfillRunsOnlyWhenNoOtherWorkWaits holds the pHash backfill below
// every other kind: below previews and sprites (Generation) in particular.
func TestBackfillRunsOnlyWhenNoOtherWorkWaits(t *testing.T) {
	control, _ := controllerIn("standard")
	// With nothing else waiting, backfill takes what the reserves leave: 4
	// permits less hashing's and fingerprinting's reserved one each.
	stopBackfill := holdForever(t, control, Backfill, 3)
	eventually(t, time.Second, func() bool { return control.inUse() == 2 },
		"backfill holds %d permits, want 2 of standard's 4", control.inUse())
	if release, ok := acquireWithin(control, Hashing, 200*time.Millisecond); !ok {
		t.Fatal("hashing's reserved permit was taken by backfill")
	} else {
		release()
	}
	stopBackfill()

	// With one generation running and nothing waiting, a backfill is admitted.
	stopGeneration := holdForever(t, control, Generation, 1)
	eventually(t, time.Second, func() bool { return control.inUse() == 1 }, "generation did not start")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backfillGranted := make(chan func(), 1)
	go func() {
		release, err := control.Wait(ctx, Backfill, nil)
		if err == nil {
			backfillGranted <- release
		}
	}()
	var release func()
	select {
	case release = <-backfillGranted:
	case <-time.After(time.Second):
		t.Fatal("backfill was not admitted while nothing else waited")
	}
	release()
	stopGeneration()

	// A preview or sprite (generation) waits beside a backfill while the
	// budget is full. When permits free, generation goes first, and the
	// backfill waits while the reserves would not be covered.
	// Metadata lookups take no shared permit, so a running generation fills
	// the fourth.
	stopGeneration = holdForever(t, control, Generation, 1)
	stopFingerprinting := holdForever(t, control, Fingerprinting, 1)
	stopHashing := holdForever(t, control, Hashing, 2)
	eventually(t, time.Second, func() bool { return control.inUse() == 4 }, "budget not full")
	generationGranted := make(chan func(), 1)
	go func() {
		release, err := control.Wait(ctx, Generation, nil)
		if err == nil {
			generationGranted <- release
		}
	}()
	go func() {
		release, err := control.Wait(ctx, Backfill, nil)
		if err == nil {
			backfillGranted <- release
		}
	}()
	eventually(t, time.Second, func() bool { return control.waitingFor(Generation) == 1 && control.waitingFor(Backfill) == 1 },
		"waiters did not queue")
	stopHashing()
	select {
	case release = <-generationGranted:
		defer release()
	case release = <-backfillGranted:
		release()
		t.Fatal("backfill took a permit while generation waited")
	case <-time.After(time.Second):
		t.Fatal("no waiter was admitted")
	}
	select {
	case release = <-backfillGranted:
		release()
		t.Fatal("backfill took a permit the hashing and fingerprinting reserves need")
	case <-time.After(300 * time.Millisecond):
	}
	stopGeneration()
	stopFingerprinting()
}
