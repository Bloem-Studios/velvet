package generatedassets

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// resolvePinnedTool finds the binary a test runs: the one env names when it
// is set (pinned, and an error if it cannot be found, so a pinned run never
// falls back to whatever is on PATH), else name on PATH.
func resolvePinnedTool(env, name string) (string, bool, error) {
	if pinned := strings.TrimSpace(os.Getenv(env)); pinned != "" {
		path, err := exec.LookPath(pinned)
		if err != nil {
			return "", true, fmt.Errorf("%s=%s: %w", env, pinned, err)
		}
		return path, true, nil
	}
	path, err := exec.LookPath(name)
	return path, false, err
}

// pinnedToolOrSkip is resolvePinnedTool for an optional test: a missing
// pinned binary fails the test, and only a missing unpinned one skips it.
func pinnedToolOrSkip(t *testing.T, env, name string) string {
	t.Helper()
	path, pinned, err := resolvePinnedTool(env, name)
	switch {
	case err != nil && pinned:
		t.Fatalf("pinned %s is missing: %v", name, err)
	case err != nil:
		t.Skipf("%s is not on PATH and %s is unset: %v", name, env, err)
	}
	return path
}

// TestPinnedToolHonoursItsEnvironmentVariable: a binary named by its
// environment variable is the one used, a pinned binary that is missing is an
// error rather than a fallback to PATH, and only an unpinned tool missing
// from PATH may be skipped.
func TestPinnedToolHonoursItsEnvironmentVariable(t *testing.T) {
	root := t.TempDir()
	pinned := filepath.Join(root, "ffmpeg-pinned")
	if err := os.WriteFile(pinned, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(onPath, "ffmpeg"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)

	t.Setenv("VELVET_TEST_TOOL", pinned)
	if path, isPinned, err := resolvePinnedTool("VELVET_TEST_TOOL", "ffmpeg"); err != nil || !isPinned || path != pinned {
		t.Fatalf("pinned tool = %q/%t/%v, want %q from the environment", path, isPinned, err, pinned)
	}
	t.Setenv("VELVET_TEST_TOOL", filepath.Join(root, "missing"))
	if path, isPinned, err := resolvePinnedTool("VELVET_TEST_TOOL", "ffmpeg"); err == nil || !isPinned {
		t.Fatalf("missing pinned tool = %q/%t/%v, want an error, never the PATH ffmpeg", path, isPinned, err)
	}
	t.Setenv("VELVET_TEST_TOOL", "")
	if path, isPinned, err := resolvePinnedTool("VELVET_TEST_TOOL", "ffmpeg"); err != nil || isPinned ||
		path != filepath.Join(onPath, "ffmpeg") {
		t.Fatalf("unpinned tool = %q/%t/%v, want the PATH ffmpeg", path, isPinned, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, isPinned, err := resolvePinnedTool("VELVET_TEST_TOOL", "ffmpeg"); err == nil || isPinned {
		t.Fatalf("unpinned missing tool = %t/%v, want an unpinned error", isPinned, err)
	}
}
