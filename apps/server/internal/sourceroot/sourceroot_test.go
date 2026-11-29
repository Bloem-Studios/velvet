package sourceroot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The resolver refuses a locator that is not an
// absolute local path, touching nothing, and resolves an absolute one as the
// kernel does: with a/jump -> b/child, "a/jump/../lib" is b/lib.
func TestTheResolverRefusesUnresolvedLocatorsAndResolvesAsWritten(t *testing.T) {
	for _, locator := range []string{"legacy/media", "./media", "smb://nas/share", ""} {
		if _, err := Resolve(locator); !errors.Is(err, ErrSourceUnresolved) {
			t.Fatalf("Resolve(%q) = %v; want it unresolved", locator, err)
		}
		if _, err := Path(locator, "video.mp4"); !errors.Is(err, ErrSourceUnresolved) {
			t.Fatalf("Path(%q) = %v; want it unresolved", locator, err)
		}
		if _, err := Absolute(locator); !errors.Is(err, ErrSourceUnresolved) {
			t.Fatalf("Absolute(%q) = %v; want it unresolved", locator, err)
		}
	}
	if absolute, err := Absolute("/missing/a/../b"); err != nil || absolute != "/missing/a/../b" {
		t.Fatalf("Absolute = %q, %v; want it as written, nothing touched", absolute, err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"a/lib", "b/child", "b/lib"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "b", "child"), filepath.Join(base, "a", "jump")); err != nil {
		t.Fatal(err)
	}
	resolved, err := Resolve(base + "/a/jump/../lib")
	if err != nil || resolved != filepath.Join(base, "b", "lib") {
		t.Fatalf("Resolve = %q, %v; want b/lib", resolved, err)
	}
	if path, err := Path(base+"/a/jump/..", "lib/video.mp4"); err != nil || path != base+"/a/jump/../lib/video.mp4" {
		t.Fatalf("Path = %q, %v; want it kept as written", path, err)
	}
}
