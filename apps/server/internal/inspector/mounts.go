package inspector

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
)

// A media path lookup is accounted to the mount its source leads to, so
// several source locators on one dead mount share that mount's slots and
// stall. One code path works that out:
//
//  1. The locator as written is placed by the mount table alone (read on
//     every lookup without touching any mount; listMountPoints per platform):
//     the longest listed mount point other than "/" that holds it, or the
//     locator itself. A locator that is not an absolute local path (a
//     relative path saved before those were refused, or a URL such as
//     smb://...) is its own mount and is never resolved against the working
//     directory. The locator is never cleaned: "jump/.." in it is resolved as
//     the kernel resolves it.
//  2. Where the locator leads (mountOfRoot: walking it one component at a
//     time, following symlinks) is worked out on a resolver slot of that
//     as-written mount, under the caller's context capped at
//     mountClassifyTimeout, since it reads the file system. It reads the
//     components on the root file system, and inside a listed mount only the
//     links a healthy lookup found there (learnedLinks), never one in a
//     stalled mount. Link text is followed as the kernel follows it: ".."
//     applies to the component before it once that is resolved, never
//     cleaned away across a link. A component that cannot be read because its
//     mount fails the way a network mount fails ends the step with that
//     error, which cools the as-written mount down (mountIOError).
//  3. If step 2 does not finish in time (or the as-written mount is
//     stalled), the lookup is accounted to the as-written mount: never to a
//     guessed healthy one.
//
// "/" is never a key: a locator that leads under no listed mount, or with no
// mount table at all, stands for its own mount, so one dead share never
// stalls every local path. Only where learned links are is kept, never where
// they lead, so nothing learned can go stale.

// mountOfRoot works out, on a resolver slot, the mount an absolute locator
// leads to, or the network-mount error that stopped it; tests replace it.
var mountOfRoot = systemMountOf

// readMountTable reads the platform's mount table; tests replace it.
var readMountTable = listMountPoints

// readComponent reads one path component in place: its link target, whether
// it is a link, and a network-mount error that kept it from being read;
// tests replace it.
var readComponent = readLinkInPlace

// errStopWalk ends a walk at a component it must not touch, without error.
var errStopWalk = errors.New("the walk stops here")

// mountClassifyTimeout caps working out where a locator leads; a caller's
// sooner deadline wins.
var mountClassifyTimeout = 2 * time.Second

const (
	// learnedLinksCap bounds the locators whose links inside mounts are kept,
	// least recently used first out.
	learnedLinksCap = 4096
	// maxLinkHops bounds the links one walk follows, as the kernel does.
	maxLinkHops = 40
)

// learnedLinks maps an absolute locator to the symlinks inside listed mounts
// that a healthy lookup followed on its way: only where they are, never where
// they lead.
var learnedLinks = struct {
	mutex   sync.Mutex
	entries map[string]*learnedLocator
	clock   uint64
}{entries: map[string]*learnedLocator{}}

type learnedLocator struct {
	links map[string]bool
	used  uint64
}

// mountOf is the mount a lookup under root is accounted to (steps 1 to 3).
func mountOf(ctx context.Context, root string) string {
	locator := root
	if !filepath.IsAbs(locator) {
		return locator
	}
	written := locator
	if points, err := readMountTable(); err == nil {
		written = longestMountPrefix(locator, points, locator)
	}
	classifyCtx, cancel := context.WithTimeout(ctx, mountClassifyTimeout)
	defer cancel()
	classify := mountOfRoot
	mount, err := runOnMountKey(classifyCtx, written, func() (string, error) { return classify(locator) })
	if err != nil || mount == "" {
		return written
	}
	return mount
}

// systemMountOf walks an absolute locator to where it leads and places that
// by the mount table. It reads the file system, so it runs on a resolver
// slot; a network-mount error that stops it is returned.
func systemMountOf(locator string) (string, error) {
	walked, err := sourceroot.Absolute(locator)
	if err != nil {
		return locator, nil
	}
	points, err := readMountTable()
	if err != nil {
		return locator, nil
	}
	known := learnedLinksOf(locator)
	read := readComponent
	path, err := walkLocator(walked, points, func(path, mount string) (string, bool, error) {
		switch {
		case mount == "":
			return read(path) // the root file system
		case !known[path]:
			return "", false, nil // inside a mount and not a learned link: not touched
		case mountStalled(mount):
			return "", false, errStopWalk // a learned link on a stalled mount: stop here
		default:
			return read(path)
		}
	})
	if err != nil {
		return locator, err
	}
	return longestMountPrefix(path, points, locator), nil
}

// readLinkInPlace reads a component: its link target and whether it is a
// link. A missing or unreadable component is taken as a directory, except
// when it fails the way a network mount fails: that error is returned.
func readLinkInPlace(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if mountIOError(err) {
			return "", false, err
		}
		return "", false, nil
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", false, nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		if mountIOError(err) {
			return "", false, err
		}
		return "", false, nil
	}
	return target, true, nil
}

// walkLocator follows locator one component at a time, as the kernel
// resolves a path: a link's text replaces it, and ".." steps back from the
// resolved component before it. read is asked about each component, with the
// listed mount it lies in ("" for the root file system), and answers its link
// target and whether it is a link. It ends the walk at that component with
// errStopWalk (no error) or any other error (returned), and the walk also
// ends there past maxLinkHops.
func walkLocator(locator string, points []string, read func(path, mount string) (string, bool, error)) (string, error) {
	remaining := splitPath(locator)
	current := string(filepath.Separator)
	hops := 0
	for len(remaining) > 0 {
		name := remaining[0]
		remaining = remaining[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, name)
		target, isLink, err := read(next, longestMountPrefix(next, points, ""))
		if errors.Is(err, errStopWalk) || (err == nil && isLink && hops >= maxLinkHops) {
			return next, nil
		}
		if err != nil {
			return next, err
		}
		if !isLink {
			current = next
			continue
		}
		hops++
		if filepath.IsAbs(target) {
			current = string(filepath.Separator)
		}
		remaining = append(splitPath(target), remaining...)
	}
	return current, nil
}

// splitPath splits a path or link text into its components as written: it
// does not clean it, since ".." after a link means the link's parent.
func splitPath(path string) []string {
	return strings.Split(path, string(filepath.Separator))
}

// mountStalled reports a mount the resolver is skipping.
func mountStalled(mount string) bool {
	resolver := &mediaPathResolver
	resolver.mutex.Lock()
	defer resolver.mutex.Unlock()
	state := resolver.mounts[mount]
	return state != nil && (state.stuck > 0 || resolver.now().Before(state.cooldown))
}

// learnLinks records, after a lookup under root succeeded and on that
// lookup's resolver slot, the symlinks inside listed mounts it followed. A
// component that fails the way a network mount fails stops it, and that error
// is returned, so the slot cools the mount down; nothing is learned then.
func learnLinks(root string) error {
	locator, err := sourceroot.Absolute(root)
	if err != nil {
		return nil // an unresolved locator is never walked
	}
	points, err := readMountTable()
	if err != nil {
		return nil
	}
	read := readComponent
	var found []string
	if _, err := walkLocator(locator, points, func(path, mount string) (string, bool, error) {
		target, isLink, err := read(path)
		if isLink && mount != "" {
			found = append(found, path)
		}
		return target, isLink, err
	}); err != nil {
		return err
	}
	rememberLinks(locator, found)
	return nil
}

// rememberLinks keeps a locator's links inside mounts, evicting the least
// recently used locator past learnedLinksCap. No links, no entry.
func rememberLinks(locator string, links []string) {
	learnedLinks.mutex.Lock()
	defer learnedLinks.mutex.Unlock()
	if len(links) == 0 {
		delete(learnedLinks.entries, locator)
		return
	}
	set := make(map[string]bool, len(links))
	for _, link := range links {
		set[link] = true
	}
	learnedLinks.clock++
	learnedLinks.entries[locator] = &learnedLocator{links: set, used: learnedLinks.clock}
	if len(learnedLinks.entries) <= learnedLinksCap {
		return
	}
	oldest, oldestUse := "", ^uint64(0)
	for key, entry := range learnedLinks.entries {
		if entry.used < oldestUse {
			oldest, oldestUse = key, entry.used
		}
	}
	delete(learnedLinks.entries, oldest)
}

func learnedLinksOf(locator string) map[string]bool {
	learnedLinks.mutex.Lock()
	defer learnedLinks.mutex.Unlock()
	entry := learnedLinks.entries[locator]
	if entry == nil {
		return nil
	}
	learnedLinks.clock++
	entry.used = learnedLinks.clock
	return entry.links
}

// ForgetSourceRoot drops what lookups learned about a source locator; call it
// when the source is removed or its locator changes.
func ForgetSourceRoot(locator string) {
	learnedLinks.mutex.Lock()
	defer learnedLinks.mutex.Unlock()
	delete(learnedLinks.entries, locator)
}

func forgetLearnedLinks() {
	learnedLinks.mutex.Lock()
	defer learnedLinks.mutex.Unlock()
	learnedLinks.entries = map[string]*learnedLocator{}
}

// longestMountPrefix is the longest mount point other than "/" that contains
// path, or fallback when none does.
func longestMountPrefix(path string, points []string, fallback string) string {
	best := ""
	for _, point := range points {
		point = filepath.Clean(point)
		if point == "/" || point == "." {
			continue
		}
		contains := path == point || strings.HasPrefix(path, point+string(filepath.Separator))
		if contains && len(point) > len(best) {
			best = point
		}
	}
	if best == "" {
		return fallback
	}
	return best
}

// parseMountInfo reads the mount points from a /proc/self/mountinfo stream.
// Its fields are separated by single ASCII spaces, and a space, tab, newline
// or backslash inside a field is octal-escaped, so it splits on " " only: any
// other character, a no-break space included, is part of the path.
func parseMountInfo(reader io.Reader) ([]string, error) {
	points := make([]string, 0, 32)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		// ID parent major:minor root mount-point options ...
		fields := strings.Split(scanner.Text(), " ")
		if len(fields) < 5 || fields[4] == "" {
			continue
		}
		points = append(points, unescapeMountField(fields[4]))
	}
	return points, scanner.Err()
}

// unescapeMountField undoes mountinfo's octal escapes (\040 is a space).
func unescapeMountField(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}
	var builder strings.Builder
	for index := 0; index < len(field); index++ {
		if field[index] == '\\' && index+3 < len(field) {
			if value, err := strconv.ParseUint(field[index+1:index+4], 8, 8); err == nil {
				builder.WriteByte(byte(value))
				index += 3
				continue
			}
		}
		builder.WriteByte(field[index])
	}
	return builder.String()
}
