package generatedassets

import (
	"math"
	"os"
	"path"
	"strconv"
	"strings"
)

func cgroupCPULimit(readFile func(string) ([]byte, error)) (int, bool) {
	quota, ok := cgroupCPUCapacity(readFile)
	return int(math.Ceil(quota)), ok
}

// cgroupCPUCapacity is the tightest CPU quota on the process's own cgroup
// and every ancestor of it. Membership comes from
// /proc/self/cgroup and the mounts from /proc/self/mountinfo, so a quota set
// below the hierarchy's root (a systemd service, a nested container) is
// found. cgroup v2 reads cpu.max; v1 reads cpu.cfs_quota_us and
// cpu.cfs_period_us of the cpu controller. It reports false when no quota
// applies or the files cannot be read. readFile reads an absolute path.
func cgroupCPUCapacity(readFile func(string) ([]byte, error)) (float64, bool) {
	membership, err := readFile("/proc/self/cgroup")
	if err != nil {
		return 0, false
	}
	mountinfo, err := readFile("/proc/self/mountinfo")
	if err != nil {
		return 0, false
	}
	mounts := parseCgroupMounts(string(mountinfo))
	best, found := 0.0, false
	consider := func(cpus float64, ok bool) {
		if ok && (!found || cpus < best) {
			best, found = cpus, true
		}
	}
	// Lines end at the newline only: a cgroup path may itself end in a space.
	for _, line := range strings.Split(string(membership), "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) != 3 {
			continue
		}
		controllers, cgroupPath := fields[1], fields[2]
		if fields[0] == "0" && controllers == "" {
			for _, mount := range mounts {
				if mount.fsType == "cgroup2" {
					walkCgroup(mount, cgroupPath, func(dir string) {
						payload, err := readFile(path.Join(dir, "cpu.max"))
						if err == nil {
							consider(parseCPUCapacity(strings.Fields(string(payload))))
						}
					})
				}
			}
			continue
		}
		if !containsOption(controllers, "cpu") {
			continue
		}
		for _, mount := range mounts {
			if mount.fsType != "cgroup" || !containsOption(mount.superOptions, "cpu") {
				continue
			}
			walkCgroup(mount, cgroupPath, func(dir string) {
				quota, quotaErr := readFile(path.Join(dir, "cpu.cfs_quota_us"))
				period, periodErr := readFile(path.Join(dir, "cpu.cfs_period_us"))
				if quotaErr == nil && periodErr == nil {
					consider(parseCPUCapacity([]string{strings.TrimSpace(string(quota)), strings.TrimSpace(string(period))}))
				}
			})
		}
	}
	return best, found
}

// cgroupMount is one cgroup filesystem from mountinfo: the hierarchy path
// mounted (root), where, its type and its super options.
type cgroupMount struct {
	root, mountPoint, fsType, superOptions string
}

func parseCgroupMounts(mountinfo string) []cgroupMount {
	var mounts []cgroupMount
	for _, line := range strings.Split(mountinfo, "\n") {
		fields := strings.Fields(line)
		separator := -1
		for index, field := range fields {
			if field == "-" {
				separator = index
				break
			}
		}
		if separator < 5 || len(fields) < separator+4 {
			continue
		}
		fsType := fields[separator+1]
		if fsType != "cgroup" && fsType != "cgroup2" {
			continue
		}
		mounts = append(mounts, cgroupMount{root: unescapeMountField(fields[3]),
			mountPoint: unescapeMountField(fields[4]), fsType: fsType, superOptions: fields[separator+3]})
	}
	return mounts
}

// walkCgroup visits the directory of cgroupPath under mount and each parent
// up to the mount point. A cgroup outside the mounted subtree is not visited.
func walkCgroup(mount cgroupMount, cgroupPath string, visit func(string)) {
	cgroupPath, root := path.Clean("/"+cgroupPath), path.Clean("/"+mount.root)
	relative := cgroupPath
	if root != "/" {
		if cgroupPath != root && !strings.HasPrefix(cgroupPath, root+"/") {
			return
		}
		relative = strings.TrimPrefix(cgroupPath, root)
	}
	top := path.Clean(mount.mountPoint)
	for dir := path.Join(top, relative); ; dir = path.Dir(dir) {
		visit(dir)
		if dir == top || dir == "/" || dir == "." {
			return
		}
	}
}

// unescapeMountField decodes mountinfo's octal escapes (\040 for a space).
func unescapeMountField(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}
	var builder strings.Builder
	for index := 0; index < len(field); index++ {
		if field[index] == '\\' && index+3 < len(field) {
			if value, err := strconv.ParseUint(field[index+1:index+4], 8, 8); err == nil {
				builder.WriteByte(byte(value))
				index += 3
				continue
			}
		}
		builder.WriteByte(field[index])
	}
	return builder.String()
}

func containsOption(options, option string) bool {
	for _, candidate := range strings.Split(options, ",") {
		if candidate == option {
			return true
		}
	}
	return false
}

// parseCPUCapacity reads the quota and period in microseconds.
func parseCPUCapacity(fields []string) (float64, bool) {
	if len(fields) != 2 || fields[0] == "max" {
		return 0, false
	}
	quota, quotaErr := strconv.ParseInt(fields[0], 10, 64)
	period, periodErr := strconv.ParseInt(fields[1], 10, 64)
	if quotaErr != nil || periodErr != nil || quota <= 0 || period <= 0 {
		return 0, false
	}
	return float64(quota) / float64(period), true
}

// osCgroupCPULimit is cgroupCPULimit over the real procfs and cgroup files.
func osCgroupCPULimit() (int, bool) { return cgroupCPULimit(os.ReadFile) }
