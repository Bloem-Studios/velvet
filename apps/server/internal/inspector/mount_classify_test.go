package inspector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Working out where a locator leads runs on a
// resolver slot under the caller's deadline: a root file system component
// that blocks keeps the caller to its deadline, and the lookup is accounted
// to the locator itself.
func TestABlockingRootComponentKeepsTheCallerToItsDeadline(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/"} })
	release := make(chan struct{})
	readComponent = func(path string) (string, bool, error) {
		if path == "/srv/blocking" {
			<-release
		}
		return "", false, nil
	}
	resolveMediaPath = func(root, relative string) (string, error) { return filepath.Join(root, relative), nil }
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		resetMediaPathResolverForTest(t)
		readComponent, resolveMediaPath = readLinkInPlace, safeMediaPath
	})
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := lookupWithin("/srv/blocking/library", 50*time.Millisecond)
		done <- err
	}()
	select {
	case err := <-done:
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("a 50 ms caller returned after %s", elapsed)
		}
		if !errors.Is(err, errMountStalled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("lookup behind a blocking component = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a blocking root file system component held the caller past its deadline")
	}
	if _, err := lookupWithin("/srv/blocking/library", time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("the locator after its lookup stuck = %v; want it stalled, as its own mount", err)
	}
	if path, err := lookupWithin("/srv/other", time.Second); err != nil || path != "/srv/other/video.mp4" {
		t.Fatalf("another locator = %q, %v; want it untouched", path, err)
	}
}

// A short caller returns on its own deadline while
// its mount's slots are busy, even with a learned link to read there.
func TestAShortCallerReturnsOnItsDeadlineWhileItsMountIsBusy(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/", "/mnt/a"} })
	release := make(chan struct{})
	resolveMediaPath = func(root, relative string) (string, error) {
		if strings.HasPrefix(root, "/mnt/a/busy") {
			<-release
		}
		return filepath.Join(root, relative), nil
	}
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		resetMediaPathResolverForTest(t)
		resolveMediaPath = safeMediaPath
	})
	for range mediaPathResolverSlotsPerMount {
		go func() { _, _ = lookupWithin("/mnt/a/busy", 5*time.Second) }()
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mediaPathResolver.mutex.Lock()
		state := mediaPathResolver.mounts["/mnt/a"]
		busy := state != nil && state.inflight == mediaPathResolverSlotsPerMount
		mediaPathResolver.mutex.Unlock()
		if busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the mount never got busy")
		}
	}
	rememberLinks("/mnt/a/shows", []string{"/mnt/a/shows"})
	start := time.Now()
	if _, err := lookupWithin("/mnt/a/shows", 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lookup on a busy mount = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("a 20 ms caller returned after %s", elapsed)
	}
}

// Link text is followed as the kernel follows it:
// with a/jump -> b/child, "a/jump/../lib" is b/lib, not a/lib.
func TestALinkThenDotDotResolvesAsTheKernelDoes(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(base, "a"), filepath.Join(base, "b")
	for _, dir := range []string{filepath.Join(a, "lib"), filepath.Join(b, "child"), filepath.Join(b, "lib")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "video.mp4"), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	relink(t, filepath.Join(a, "jump"), filepath.Join(b, "child"))
	source := filepath.Join(base, "source")
	relink(t, source, filepath.Join(a, "jump")+string(filepath.Separator)+".."+string(filepath.Separator)+"lib")
	useMountTable(t, func() []string { return []string{"/", a, b} })
	path, err := lookupWithin(source, time.Second)
	if err != nil || path != filepath.Join(b, "lib", "video.mp4") {
		t.Fatalf("the kernel resolves the source to %q, %v; want b/lib", path, err)
	}
	if got := keyOf(source); got != b {
		t.Fatalf("source keyed %q; want %s, where the kernel resolves it", got, b)
	}
}

// A relative locator is its own mount; nothing is
// resolved against the working directory.
func TestARelativeLocatorIsItsOwnMount(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/"} })
	var reads int
	readComponent = func(string) (string, bool, error) { reads++; return "", false, nil }
	t.Cleanup(func() { readComponent = readLinkInPlace })
	for _, locator := range []string{"library-a", "./library-b"} {
		if got := mountOf(context.Background(), locator); got != locator {
			t.Fatalf("%s is keyed %q; want itself", locator, got)
		}
	}
	if reads != 0 {
		t.Fatalf("%d components read for relative locators", reads)
	}
}

// A tail read failing the way a network mount
// fails cools that mount down, so the next file is not probed against it
// until the cool-down passes.
func TestATailReadMountErrorCoolsTheMountDown(t *testing.T) {
	failMediaReads(t, &os.PathError{Op: "read", Path: "video.mp4", Err: syscall.EIO})
	var mutex sync.Mutex
	now := time.Now()
	mediaPathResolver.mutex.Lock()
	mediaPathResolver.now = func() time.Time {
		mutex.Lock()
		defer mutex.Unlock()
		return now
	}
	mediaPathResolver.mutex.Unlock()
	dir := mediaDirectory(t)
	config := Config{Path: fakeProbe(t, "exec sleep 30"), Timeout: 200 * time.Millisecond}
	work := storage.InspectionWork{BlobID: "eio", Locations: []storage.InspectionLocation{
		{SourceRoot: dir, RelativePath: "video.mp4"}}}
	var deferred ProbeDeferredError
	if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
		t.Fatalf("probe whose tail read failed with EIO = %v; want a deferral", err)
	}
	if _, err := lookupWithin(dir, time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("lookup on the mount after its EIO = %v; want it cooling down", err)
	}
	mutex.Lock()
	now = now.Add(stalledMountCooldown + time.Second)
	mutex.Unlock()
	if _, err := lookupWithin(dir, time.Second); err != nil {
		t.Fatalf("lookup after the cool-down = %v", err)
	}
}
