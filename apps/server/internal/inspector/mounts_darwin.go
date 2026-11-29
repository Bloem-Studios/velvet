//go:build darwin

package inspector

import (
	"golang.org/x/sys/unix"
)

// listMountPoints lists the mount points with getfsstat(MNT_NOWAIT), which
// returns the kernel's cached table without asking any mount.
func listMountPoints() ([]string, error) {
	count, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	stats := make([]unix.Statfs_t, count+8)
	count, err = unix.Getfsstat(stats, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	points := make([]string, 0, count)
	for _, stat := range stats[:count] {
		name := stat.Mntonname[:]
		end := 0
		for end < len(name) && name[end] != 0 {
			end++
		}
		points = append(points, string(name[:end]))
	}
	return points, nil
}
