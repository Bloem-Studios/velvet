package generatedassets

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/confinedfile"
)

// legacyWorkingDirectory makes the working directory hold legacy/media/video.mp4,
// what a relative locator "legacy/media" would find if anything resolved it there.
func legacyWorkingDirectory(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "legacy", "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "legacy", "media", "video.mp4"), []byte("unrelated"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	return base
}

// Generated assets never read a relative source
// root against the working directory.
func TestGeneratedAssetsNeverReadAnUnresolvedSource(t *testing.T) {
	legacyWorkingDirectory(t)
	if path, err := safeMediaPath("legacy/media", "video.mp4"); !errors.Is(err, confinedfile.ErrRootNotAbsolute) {
		t.Fatalf("media path under a relative root = %q, %v; want it refused", path, err)
	}
}
