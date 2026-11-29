package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// failingDrain is a repository whose VR re-evaluation batches fail, or block
// until they are cut off when they take more than blockAbove scenes.
type failingDrain struct {
	Repository
	calls      int
	block      bool
	blockAbove int
	sizes      []int
}

func (drain *failingDrain) ReevaluateQueuedVRScenes(ctx context.Context, limit int) (int, error) {
	drain.calls++
	drain.sizes = append(drain.sizes, limit)
	if drain.block && limit > drain.blockAbove {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	if drain.block {
		return 0, nil
	}
	return 0, errors.New("lock timeout")
}

// A failing re-evaluation batch never fails the recovery pass and backs off
// instead of retrying on every pass.
func TestVRReevaluationBacksOffAfterAFailure(t *testing.T) {
	drain := &failingDrain{}
	service, err := New(drain)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil {
		t.Fatalf("a failed batch failed the pass: %v", err)
	}
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil || drain.calls != 1 {
		t.Fatalf("the drain retried at once: %d calls, %v", drain.calls, err)
	}
	service.mutex.Lock()
	backoff, retryAt := service.vrReevaluationBackoff, service.vrReevaluationRetryAt
	service.vrReevaluationRetryAt = time.Time{}
	service.mutex.Unlock()
	if backoff < recoveryInterval || !retryAt.After(time.Now()) {
		t.Fatalf("no back-off: %s until %s", backoff, retryAt)
	}
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil {
		t.Fatal(err)
	}
	service.mutex.Lock()
	doubled := service.vrReevaluationBackoff
	service.mutex.Unlock()
	if doubled != 2*backoff {
		t.Fatalf("back-off did not grow: %s then %s", backoff, doubled)
	}
}

// A batch the pass budget cuts off is a normal yield: the pass ends within
// its budget, nothing backs off, and the next pass takes half as many scenes,
// down to one; a batch that finishes doubles the size again.
func TestVRReevaluationBudgetCutOffShrinksTheBatch(t *testing.T) {
	drain := &failingDrain{block: true, blockAbove: 1}
	service, err := New(drain)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > vrReevaluationBudget+time.Second {
		t.Fatalf("a waiting batch held the pass for %s", elapsed)
	}
	service.mutex.Lock()
	retryAt, backoff, size := service.vrReevaluationRetryAt, service.vrReevaluationBackoff, service.vrReevaluationBatch
	service.mutex.Unlock()
	if !retryAt.IsZero() || backoff != 0 {
		t.Fatalf("a budget cut-off backed off: %s until %s", backoff, retryAt)
	}
	if size != storage.MaxVRReevaluationBatch/2 {
		t.Fatalf("batch size after a cut-off = %d, want %d", size, storage.MaxVRReevaluationBatch/2)
	}
	// Shrink to one scene without waiting out each budget.
	service.mutex.Lock()
	service.vrReevaluationBatch = 2
	service.mutex.Unlock()
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.reevaluateQueuedVRScenes(context.Background()); err != nil {
		t.Fatal(err)
	}
	last := drain.sizes[len(drain.sizes)-1]
	service.mutex.Lock()
	size = service.vrReevaluationBatch
	service.mutex.Unlock()
	if last != 1 || size != 2 {
		t.Fatalf("sizes %v, next size %d: want a one-scene batch and then two", drain.sizes, size)
	}
}
