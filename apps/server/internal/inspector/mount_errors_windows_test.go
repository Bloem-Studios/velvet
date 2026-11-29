//go:build windows

package inspector

import (
	"fmt"
	"os"
	"syscall"
	"testing"
)

// Windows' own network-share errors are the mount
// not answering.
func TestWindowsNetworkShareErrorsAreTheMount(t *testing.T) {
	for _, errno := range []syscall.Errno{53, 59, 64, 121} {
		err := &os.PathError{Op: "read", Path: `\\nas\\media\\video.mp4`, Err: errno}
		if !mountIOError(err) || !mountNotAnswering(fmt.Errorf("sample: %w", err)) {
			t.Fatalf("errno %d is not taken as the mount", errno)
		}
	}
}
