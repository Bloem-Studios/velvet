package generatedassets

import (
	"os"
	"testing"
)

// fakeProcFS is a file tree for cgroupCPULimit: absolute paths to contents.
type fakeProcFS map[string]string

func (files fakeProcFS) read(path string) ([]byte, error) {
	contents, ok := files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(contents), nil
}

const cgroup2Mount = "29 23 0:26 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime shared:4 - cgroup2 cgroup2 rw,nsdelegate\n"

// TestCgroupCPULimitTakesTheTightestQuotaOnTheProcessPath resolves the
// process's cgroup through /proc/self/cgroup and /proc/self/mountinfo and
// takes the tightest quota of that cgroup and its ancestors, as a nested
// systemd service or container hierarchy sets it.
func TestCgroupCPULimitTakesTheTightestQuotaOnTheProcessPath(t *testing.T) {
	for _, test := range []struct {
		name  string
		files fakeProcFS
		want  int
		ok    bool
	}{
		{name: "v2 quota on an ancestor of a systemd service", want: 4, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":                                  "0::/system.slice/velvet.service\n",
			"/proc/self/mountinfo":                               "22 1 8:1 / / rw - ext4 /dev/sda1 rw\n" + cgroup2Mount,
			"/sys/fs/cgroup/cpu.max":                             "max 100000\n",
			"/sys/fs/cgroup/system.slice/cpu.max":                "400000 100000\n",
			"/sys/fs/cgroup/system.slice/velvet.service/cpu.max": "max 100000\n",
			"/sys/fs/cgroup/unrelated.slice/cpu.max":             "100000 100000\n",
		}},
		{name: "v2 tighter quota on the leaf", want: 2, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":                                  "0::/system.slice/velvet.service\n",
			"/proc/self/mountinfo":                               cgroup2Mount,
			"/sys/fs/cgroup/system.slice/cpu.max":                "800000 100000\n",
			"/sys/fs/cgroup/system.slice/velvet.service/cpu.max": "150000 100000\n",
		}},
		{name: "v2 container namespace", want: 3, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":      "0::/\n",
			"/proc/self/mountinfo":   cgroup2Mount,
			"/sys/fs/cgroup/cpu.max": "250000 100000\n",
		}},
		{name: "v2 mount of a subtree", want: 6, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":            "0::/kubepods/pod-a/ctr-b\n",
			"/proc/self/mountinfo":         "40 30 0:26 /kubepods/pod-a /sys/fs/cgroup ro,relatime - cgroup2 cgroup2 rw\n",
			"/sys/fs/cgroup/cpu.max":       "600000 100000\n",
			"/sys/fs/cgroup/ctr-b/cpu.max": "max 100000\n",
		}},
		{name: "v1 cpu controller", want: 2, ok: true, files: fakeProcFS{
			"/proc/self/cgroup": "12:memory:/docker/abc\n4:cpu,cpuacct:/docker/abc\n1:name=systemd:/docker/abc\n",
			"/proc/self/mountinfo": "35 25 0:30 / /sys/fs/cgroup/cpu,cpuacct rw - cgroup cgroup rw,cpu,cpuacct\n" +
				"36 25 0:31 / /sys/fs/cgroup/memory rw - cgroup cgroup rw,memory\n",
			"/sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us":             "-1\n",
			"/sys/fs/cgroup/cpu,cpuacct/cpu.cfs_period_us":            "100000\n",
			"/sys/fs/cgroup/cpu,cpuacct/docker/abc/cpu.cfs_quota_us":  "150000\n",
			"/sys/fs/cgroup/cpu,cpuacct/docker/abc/cpu.cfs_period_us": "100000\n",
		}},
		{name: "mount point with an escaped space", want: 1, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":           "0::/a\n",
			"/proc/self/mountinfo":        "29 23 0:26 / /sys/fs/my\\040cgroup rw - cgroup2 cgroup2 rw\n",
			"/sys/fs/my cgroup/a/cpu.max": "50000 100000\n",
		}},
		{name: "cgroup path ending in a space", want: 1, ok: true, files: fakeProcFS{
			"/proc/self/cgroup":                               "0::/system.slice/my service \n",
			"/proc/self/mountinfo":                            cgroup2Mount,
			"/sys/fs/cgroup/cpu.max":                          "max 100000\n",
			"/sys/fs/cgroup/system.slice/my service /cpu.max": "100000 100000\n",
			"/sys/fs/cgroup/system.slice/my service/cpu.max":  "800000 100000\n",
		}},
		{name: "no quota anywhere", files: fakeProcFS{
			"/proc/self/cgroup":                 "0::/user.slice\n",
			"/proc/self/mountinfo":              cgroup2Mount,
			"/sys/fs/cgroup/cpu.max":            "max 100000\n",
			"/sys/fs/cgroup/user.slice/cpu.max": "max 100000\n",
		}},
		{name: "no procfs", files: fakeProcFS{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := cgroupCPULimit(test.files.read)
			if got != test.want || ok != test.ok {
				t.Fatalf("CPU limit = %d/%t, want %d/%t", got, ok, test.want, test.ok)
			}
		})
	}
}
