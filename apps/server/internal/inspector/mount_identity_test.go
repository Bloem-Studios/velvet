package inspector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// useMountTable makes the system mount lookup read its points from table.
// Only the platform's table read is replaced: mountOfRoot stays the real one.
func useMountTable(t *testing.T, table func() []string) {
	t.Helper()
	resetMediaPathResolverForTest(t)
	previous := readMountTable
	readMountTable = func() ([]string, error) { return table(), nil }
	t.Cleanup(func() {
		readMountTable = previous
		forgetLearnedLinks()
	})
}

// A volume that appears after earlier lookups is
// its own mount at once, not "/" until a cache expires.
func TestAVolumeMountedLaterIsItsOwnMountAtOnce(t *testing.T) {
	var mutex sync.Mutex
	points := []string{"/"}
	useMountTable(t, func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		return append([]string(nil), points...)
	})
	if got := keyOf("/Volumes/nas/media"); got != "/Volumes/nas/media" {
		t.Fatalf("a path under / only is keyed %q; want its own locator, never /", got)
	}
	mutex.Lock()
	points = []string{"/", "/Volumes/nas"}
	mutex.Unlock()
	if got := keyOf("/Volumes/nas/media"); got != "/Volumes/nas" {
		t.Fatalf("a volume mounted since the last lookup is keyed %q; want /Volumes/nas", got)
	}
}

// A library reached through a symlink on
// the root file system is keyed to the mount it lands on, read on every
// lookup, before and after a healthy lookup.
func TestASymlinkedLibraryIsKeyedToTheMountItLinksTo(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nas := filepath.Join(base, "nas")
	if err := os.MkdirAll(filepath.Join(nas, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nas, "library", "video.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "srv-library")
	if err := os.Symlink(filepath.Join(nas, "library"), link); err != nil {
		t.Fatal(err)
	}
	useMountTable(t, func() []string { return []string{"/", nas} })
	if got := keyOf(link); got != nas {
		t.Fatalf("a link on the root file system is keyed %q; want the mount it lands on, %s", got, nas)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := resolveMediaPathWithin(ctx, link, "video.mp4"); err != nil {
		t.Fatal(err)
	}
	if got := keyOf(link); got != nas {
		t.Fatalf("a link followed by a healthy lookup is keyed %q; want the mount it lands on, %s", got, nas)
	}
	if got := keyOf(filepath.Join(nas, "library")); got != nas {
		t.Fatalf("the link's target is keyed %q; want %s", got, nas)
	}
}

// A dead network share that is not in the mount
// table (an unlisted volume, or a link not yet followed) stalls only itself,
// never every local path under /.
func TestADeadShareUnderRootLeavesLocalPathsAlone(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/"} })
	release := make(chan struct{})
	resolveMediaPath = func(root, relative string) (string, error) {
		if strings.HasPrefix(root, "/nas/") {
			<-release
			return "", errors.New("input/output error")
		}
		return filepath.Join(root, relative), nil
	}
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		resolveMediaPath = safeMediaPath
		resetMediaPathResolverForTest(t)
	})
	if _, err := lookupWithin("/nas/library", 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lookup on the dead share = %v", err)
	}
	if _, err := lookupWithin("/nas/library", time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("the dead share again = %v; want it skipped", err)
	}
	for _, root := range []string{"/srv/local", "/home/media"} {
		if path, err := lookupWithin(root, time.Second); err != nil || path != filepath.Join(root, "video.mp4") {
			t.Fatalf("local path %s while the share is dead = %q, %v", root, path, err)
		}
	}
}

// keyOf is the mount the classification step places a locator on.
func keyOf(locator string) string {
	mount, _ := mountOfRoot(locator)
	return mount
}
