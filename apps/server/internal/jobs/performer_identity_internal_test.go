package jobs

import (
	"context"
	"errors"
	"testing"
)

// identityDrain records the identity check batches a recovery pass runs.
type identityDrain struct {
	Repository
	calls int
	fail  bool
}

func (drain *identityDrain) ReconcileQueuedPerformerIdentities(_ context.Context, limit int) (int, error) {
	drain.calls++
	if drain.fail {
		return 0, errors.New("lock timeout")
	}
	return limit, nil
}

// Each recovery pass checks queued performers after their applies committed; a failing check
// never fails the pass and backs off instead of retrying on every pass.
func TestRecoveryChecksQueuedPerformerIdentitiesAndBacksOff(t *testing.T) {
	drain := &identityDrain{}
	service, err := New(drain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.reconcileQueuedPerformerIdentities(context.Background()); err != nil || drain.calls != 1 {
		t.Fatalf("a pass did not check the queue: %d calls %v", drain.calls, err)
	}
	drain.fail = true
	for range 3 {
		if err := service.reconcileQueuedPerformerIdentities(context.Background()); err != nil {
			t.Fatalf("a failing check failed the pass: %v", err)
		}
	}
	if drain.calls != 2 {
		t.Fatalf("after a failure the queue was checked %d more times, want one then a back-off", drain.calls-1)
	}
}
