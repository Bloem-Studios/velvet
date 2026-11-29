//go:build linux

package generatedassets

import "syscall"

// statfsSpace reports the bytes available to this process and the size of
// the filesystem holding dir, in Linux's fragment-size units.
func statfsSpace(dir string) (available, total uint64, err error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, 0, err
	}
	available, total = statfsBytes(stat.Bavail, stat.Blocks, uint64(stat.Bsize), uint64(stat.Frsize))
	return available, total, nil
}
