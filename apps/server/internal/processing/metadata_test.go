package processing

import (
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

var errUnreadable = errors.New("database unavailable")

// Metadata lookups are network work. The GPU/CPU pause never stops them.
func TestPauseDoesNotBlockMetadataLookups(t *testing.T) {
	for mode := range modeLimits {
		t.Run(mode, func(t *testing.T) {
			control, store := controllerIn(mode)
			store.set(storage.ProcessingPolicy{Paused: true, Mode: mode}, nil)
			release, ok := acquireWithin(control, Metadata, 100*time.Millisecond)
			if !ok {
				t.Fatal("the GPU/CPU pause blocked a metadata lookup")
			}
			release()
			for _, work := range append([]Work{Gate, Backfill}, permitKinds...) {
				if release, ok := acquireWithin(control, work, 30*time.Millisecond); ok {
					release()
					t.Fatalf("%s was admitted during the GPU/CPU pause", work)
				}
			}
		})
	}
}

// A permit held by stalled Generation, Fingerprinting, Backfill or Hashing
// work never blocks a metadata lookup, and lookups take no permit from the
// shared budget.
func TestHeldSharedPermitsDoNotBlockMetadataLookups(t *testing.T) {
	for mode, limit := range modeLimits {
		t.Run(mode, func(t *testing.T) {
			control, _ := controllerIn(mode)
			var stops []func()
			for _, work := range []Work{Generation, Fingerprinting, Backfill, Hashing} {
				stops = append(stops, holdForever(t, control, work, 2*limit))
			}
			defer func() {
				for _, stop := range stops {
					stop()
				}
			}()
			eventually(t, time.Second, func() bool { return control.inUse() == limit },
				"background work holds %d permits, want the whole budget %d", control.inUse(), limit)
			var releases []func()
			for index := range 3 * limit {
				release, ok := acquireWithin(control, Metadata, 100*time.Millisecond)
				if !ok {
					t.Fatalf("metadata lookup %d waited for a held GPU/CPU permit", index+1)
				}
				releases = append(releases, release)
			}
			if got := control.inUse(); got != limit {
				t.Fatalf("metadata lookups took shared permits: %d in use, want %d", got, limit)
			}
			for _, release := range releases {
				release()
				release() // idempotent
			}
			if got := control.inUse(); got != limit {
				t.Fatalf("releasing metadata lookups changed shared permits: %d in use, want %d", got, limit)
			}
		})
	}
}

// The metadata lookups pause stops lookups only, and an unpause written by
// another process is observed.
func TestMetadataLookupsPauseBlocksOnlyMetadata(t *testing.T) {
	control, store := controllerIn("standard")
	store.set(storage.ProcessingPolicy{Mode: "standard", MetadataLookupsPaused: true}, nil)
	reasons := make(chan string, 64)
	done := make(chan error, 1)
	go func() {
		release, err := control.Wait(t.Context(), Metadata, func(reason string) {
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
		t.Fatalf("paused metadata lookup returned early: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if reason := <-reasons; reason != "Metadata lookups are paused by an administrator." {
		t.Fatalf("metadata pause reason = %q", reason)
	}
	for _, work := range append([]Work{Gate, Backfill}, permitKinds...) {
		release, ok := acquireWithin(control, work, 100*time.Millisecond)
		if !ok {
			t.Fatalf("the metadata lookups pause blocked %s", work)
		}
		release()
	}
	store.set(storage.ProcessingPolicy{Mode: "standard"}, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * policyRefreshInterval):
		t.Fatal("unpausing metadata lookups was not observed within the refresh bound")
	}
}

// Both pauses together stop every kind of work.
func TestBothPausesStopEverything(t *testing.T) {
	control, store := controllerIn("high")
	store.set(storage.ProcessingPolicy{Mode: "high", Paused: true, MetadataLookupsPaused: true}, nil)
	for _, work := range append([]Work{Gate, Metadata, Backfill}, permitKinds...) {
		if release, ok := acquireWithin(control, work, 30*time.Millisecond); ok {
			release()
			t.Fatalf("%s was admitted while both pauses are on", work)
		}
	}
}

// A metadata lookup still waits while the policy cannot be read.
func TestMetadataLookupsWaitWhilePolicyIsUnreadable(t *testing.T) {
	control, store := controllerIn("standard")
	store.set(storage.ProcessingPolicy{}, errUnreadable)
	if release, ok := acquireWithin(control, Metadata, 50*time.Millisecond); ok {
		release()
		t.Fatal("a metadata lookup was admitted while the policy could not be read")
	}
}
