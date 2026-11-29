package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestCancelledByShutdownKeepsRealRecoveryFailures(t *testing.T) {
	live := context.Background()
	closed, cancel := context.WithCancel(context.Background())
	cancel()
	failure := errors.New("database unavailable")
	cancelledPass := fmt.Errorf("find generated asset: %w", context.Canceled)

	for _, test := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"Close cancelled the pass", closed, cancelledPass, true},
		{"cancellation while the loop is live", live, cancelledPass, false},
		{"real failure during shutdown", closed, failure, false},
		{"deadline during shutdown", closed, context.DeadlineExceeded, false},
		{"real failure while live", live, failure, false},
		{"clean pass", live, nil, false},
		{"clean pass during shutdown", closed, nil, false},
	} {
		if got := cancelledByShutdown(test.ctx, test.err); got != test.want {
			t.Errorf("%s: cancelledByShutdown = %v, want %v", test.name, got, test.want)
		}
	}
}
