package faceinference

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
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

// Face inference never reads a relative source
// root against the working directory.
func TestFaceInferenceNeverReadsAnUnresolvedSource(t *testing.T) {
	legacyWorkingDirectory(t)
	payload, err := readSample(storage.OriginalImageLocation{SourceRoot: "legacy/media", RelativePath: "video.mp4"})
	if !errors.Is(err, ErrInvalid) || len(payload) != 0 {
		t.Fatalf("sample under a relative root = %d bytes, %v; want it refused", len(payload), err)
	}
}

// A converted locator is read as written: with
// a/jump -> b/child, "a/jump/../lib" reads b/lib, not a/lib.
func TestFaceInferenceReadsAConvertedLocatorAsWritten(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"a/lib", "b/child", "b/lib"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "a", "lib", "image.jpg"), []byte("wrong"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "b", "lib", "image.jpg"), []byte("right"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "b", "child"), filepath.Join(base, "a", "jump")); err != nil {
		t.Fatal(err)
	}
	payload, err := readSample(storage.OriginalImageLocation{SourceRoot: base + "/a/jump/../lib", RelativePath: "image.jpg"})
	if err != nil || string(payload) != "right" {
		t.Fatalf("sample = %q, %v; want b/lib's, as the kernel resolves the locator", payload, err)
	}
}
