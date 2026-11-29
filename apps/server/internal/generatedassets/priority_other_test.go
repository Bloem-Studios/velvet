//go:build !linux

package generatedassets

import "testing"

func TestSoftwarePHashGrabsRunAtLowPriority(t *testing.T) {
	t.Skip("this test reads every FFmpeg thread's nice value from Linux's /proc; " +
		"TestLowPriorityGrabKeepsFFmpegArgumentsAndEnvironment covers the nice command here")
}
