//go:build !windows

package inspector

// platformMountError: the POSIX codes in mountIOError cover this platform.
func platformMountError(error) bool { return false }
