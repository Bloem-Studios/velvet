//go:build !linux

package generatedassets

import "syscall"

// statfsSpace reports the bytes available to this process and the size of
// the filesystem holding dir; outside Linux the counts are in f_bsize units.
func statfsSpace(dir string) (available, total uint64, err error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, 0, err
	}
	available, total = statfsBytes(uint64(stat.Bavail), uint64(stat.Blocks), uint64(stat.Bsize), 0)
	return available, total, nil
}
