//go:build !linux

package generatedassets

import (
	"context"
	"os/exec"
	"strings"
)

// kernelIdentity is the running kernel's name and release, from uname -sr.
func kernelIdentity(ctx context.Context) (string, bool) {
	kernel, err := exec.CommandContext(ctx, "uname", "-sr").Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(kernel)), true
}
