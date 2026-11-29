package inspector

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// relinkFixture is a library link on the root file system and three listed
// mounts, a, b and c, each holding lib/video.mp4.
type relinkFixture struct {
	a, b, c, link string
}

func newRelinkFixture(t *testing.T) relinkFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixture := relinkFixture{a: filepath.Join(base, "a"), b: filepath.Join(base, "b"), c: filepath.Join(base, "c"),
		link: filepath.Join(base, "library")}
	for _, mount := range []string{fixture.a, fixture.b, fixture.c} {
		if err := os.MkdirAll(filepath.Join(mount, "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mount, "lib", "video.mp4"), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	relink(t, fixture.link, filepath.Join(fixture.a, "lib"))
	useMountTable(t, func() []string { return []string{"/", fixture.a, fixture.b, fixture.c} })
	return fixture
}

func relink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// blockLookupsInto makes path lookups that lead under any of dirs block, as
// on a dead mount, until the test ends; other lookups resolve for real.
func blockLookupsInto(t *testing.T, dirs ...string) {
	t.Helper()
	release := make(chan struct{})
	resolveMediaPath = func(root, relative string) (string, error) {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			for _, dir := range dirs {
				if resolved == dir || strings.HasPrefix(resolved, dir+string(filepath.Separator)) {
					<-release
					return "", errors.New("input/output error")
				}
			}
		}
		return safeMediaPath(root, relative)
	}
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		resolveMediaPath = safeMediaPath
		resetMediaPathResolverForTest(t)
	})
}

func stallMount(t *testing.T, dir string) {
	t.Helper()
	if _, err := lookupWithin(dir, 20*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lookup to stall %s = %v", dir, err)
	}
}

// A library re-pointed away from a stalled mount
// is looked up on its new, healthy mount at once.
func TestARepointedLibraryEscapesItsStalledOldMount(t *testing.T) {
	fixture := newRelinkFixture(t)
	if _, err := lookupWithin(fixture.link, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := keyOf(fixture.link); got != fixture.a {
		t.Fatalf("library keyed %q; want %s", got, fixture.a)
	}
	blockLookupsInto(t, fixture.a)
	stallMount(t, filepath.Join(fixture.a, "lib"))
	if _, err := lookupWithin(fixture.link, time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("library on the stalled mount = %v; want it skipped", err)
	}
	relink(t, fixture.link, filepath.Join(fixture.b, "lib"))
	path, err := lookupWithin(fixture.link, time.Second)
	if err != nil || path != filepath.Join(fixture.b, "lib", "video.mp4") {
		t.Fatalf("re-pointed library = %q, %v; want it found on its new mount", path, err)
	}
}

// A library re-pointed at a dead mount stalls that
// mount, not the healthy one it used to point at.
func TestARepointedLibraryOnADeadMountLeavesTheOldMountAlone(t *testing.T) {
	fixture := newRelinkFixture(t)
	if _, err := lookupWithin(fixture.link, time.Second); err != nil {
		t.Fatal(err)
	}
	relink(t, fixture.link, filepath.Join(fixture.b, "lib"))
	blockLookupsInto(t, fixture.b)
	stallMount(t, fixture.link)
	if path, err := lookupWithin(filepath.Join(fixture.a, "lib"), time.Second); err != nil ||
		path != filepath.Join(fixture.a, "lib", "video.mp4") {
		t.Fatalf("the old, healthy mount = %q, %v; want it untouched by the dead one", path, err)
	}
	if _, err := lookupWithin(filepath.Join(fixture.b, "lib"), time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("the dead mount = %v; want it stalled", err)
	}
}

// A link inside a mount, learned by a healthy
// lookup, is read again on every lookup (on its mount's slot), so a re-pointed
// one is followed at once while its old target is stalled.
func TestALearnedLinkInsideAMountIsReadOnEveryLookup(t *testing.T) {
	fixture := newRelinkFixture(t)
	inner := filepath.Join(fixture.a, "shows")
	relink(t, inner, filepath.Join(fixture.b, "lib"))
	if got := keyOf(inner); got != fixture.a {
		t.Fatalf("an unlearned link inside a mount is keyed %q; want the mount it is in, untouched", got)
	}
	if _, err := lookupWithin(inner, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := keyOf(inner); got != fixture.b {
		t.Fatalf("a learned link inside a mount is keyed %q; want where it leads, %s", got, fixture.b)
	}
	relink(t, inner, filepath.Join(fixture.c, "lib"))
	blockLookupsInto(t, fixture.b)
	stallMount(t, filepath.Join(fixture.b, "lib"))
	path, err := lookupWithin(inner, time.Second)
	if err != nil || path != filepath.Join(fixture.c, "lib", "video.mp4") {
		t.Fatalf("re-pointed link inside a mount = %q, %v; want it followed to its new mount", path, err)
	}
}

func learnedLinkCount() int {
	learnedLinks.mutex.Lock()
	defer learnedLinks.mutex.Unlock()
	return len(learnedLinks.entries)
}

// What lookups learn is bounded, least recently
// used first out, and a removed source's entry is dropped.
func TestLearnedLinksAreBoundedAndForgotten(t *testing.T) {
	forgetLearnedLinks()
	t.Cleanup(forgetLearnedLinks)
	links := []string{"/mnt/a/shows"}
	for index := 0; index <= learnedLinksCap; index++ {
		rememberLinks(fmt.Sprintf("/library/%d", index), links)
		if index == 1 {
			learnedLinksOf("/library/0") // used since: outlives /library/1
		}
	}
	if count := learnedLinkCount(); count != learnedLinksCap {
		t.Fatalf("%d locators kept; want the cap, %d", count, learnedLinksCap)
	}
	if learnedLinksOf("/library/1") != nil || learnedLinksOf("/library/0") == nil {
		t.Fatal("the cap did not evict the least recently used locator")
	}
	ForgetSourceRoot("/library/0")
	if learnedLinksOf("/library/0") != nil {
		t.Fatal("a removed source's links were kept")
	}
	rememberLinks("/library/2", nil)
	if learnedLinksOf("/library/2") != nil {
		t.Fatal("a locator with no links inside mounts kept an entry")
	}
}

// Mountinfo's fields are separated by ASCII
// spaces only; a no-break space is part of a path, and octal escapes are undone.
func TestMountInfoSplitsOnASCIISpacesOnly(t *testing.T) {
	input := "36 35 98:0 /mnt1 /mnt/my nas rw,noatime master:1 - ext3 /dev/root rw,errors=continue\n" +
		"37 35 0:41 / /media/two\\040words rw shared:2 - fuse /dev/fuse rw\n"
	points, err := parseMountInfo(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 || points[0] != "/mnt/my nas" || points[1] != "/media/two words" {
		t.Fatalf("mount points %q", points)
	}
}
