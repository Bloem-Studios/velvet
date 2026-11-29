//go:build linux

package inspector

import "os"

// listMountPoints reads the mount points from /proc/self/mountinfo, which the
// kernel answers without touching any mount (parseMountInfo).
func listMountPoints() ([]string, error) {
	file, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return parseMountInfo(file)
}
