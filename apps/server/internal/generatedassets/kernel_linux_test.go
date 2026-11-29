//go:build linux

package generatedassets

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The capability fingerprint names the kernel as `uname -sr` did before the
// server image lost its uname binary, so cached probe keys stay comparable.
func TestKernelIdentityMatchesUname(t *testing.T) {
	kernel, ok := kernelIdentity(context.Background())
	if !ok || !strings.HasPrefix(kernel, "Linux ") || strings.ContainsRune(kernel, 0) {
		t.Fatalf("kernelIdentity() = %q, %v; want \"Linux <release>\"", kernel, ok)
	}
	// The kernel's own names, which the runtime image can read without uname.
	ostype, err := os.ReadFile("/proc/sys/kernel/ostype")
	if err != nil {
		t.Fatal(err)
	}
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(ostype)) + " " + strings.TrimSpace(string(release)); kernel != want {
		t.Fatalf("kernelIdentity() = %q, the kernel names itself %q", kernel, want)
	}
	if _, err := exec.LookPath("uname"); err != nil {
		return // the runtime image has no uname to compare with
	}
	output, err := exec.Command("uname", "-sr").Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(output)); kernel != want {
		t.Fatalf("kernelIdentity() = %q, uname -sr = %q", kernel, want)
	}
}
