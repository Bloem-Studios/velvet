package inspector

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A lookup never resolves a locator against the
// working directory: a relative locator finds nothing there, even with the
// file present, and nothing is read for it.
func TestALookupNeverReadsTheWorkingDirectory(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "library-a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "library-a", "video.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	useMountTable(t, func() []string { return []string{"/"} })
	var mutex sync.Mutex
	var reads []string
	readComponent = func(path string) (string, bool, error) {
		mutex.Lock()
		reads = append(reads, path)
		mutex.Unlock()
		return "", false, nil
	}
	t.Cleanup(func() { resetMediaPathResolverForTest(t); readComponent = readLinkInPlace })
	if path, err := lookupWithin("library-a", time.Second); err == nil {
		t.Fatalf("a relative locator resolved to %q, under the working directory", path)
	}
	if _, err := safeMediaPath("library-a", "video.mp4"); err == nil {
		t.Fatal("safeMediaPath resolved a relative locator")
	}
	mutex.Lock()
	defer mutex.Unlock()
	if len(reads) != 0 {
		t.Fatalf("read %v for a relative locator", reads)
	}
}

// A literal "jump/.." in the locator itself is
// resolved as the kernel resolves it: with a/jump -> b/child, the locator
// "a/jump/../lib" is b/lib, both for the lookup and for its mount.
func TestALiteralDotDotLocatorResolvesAsTheKernelDoes(t *testing.T) {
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
	locator := a + "/jump/../lib"
	useMountTable(t, func() []string { return []string{"/", a, b} })
	path, err := lookupWithin(locator, time.Second)
	if err != nil || path != filepath.Join(b, "lib", "video.mp4") {
		t.Fatalf("locator %s resolved to %q, %v; want b/lib, as the kernel resolves it", locator, path, err)
	}
	if got := keyOf(locator); got != b {
		t.Fatalf("locator %s keyed %q; want %s", locator, got, b)
	}
	if got := mountOf(context.Background(), locator); got != b {
		t.Fatalf("lookups under %s are accounted to %q; want %s", locator, got, b)
	}
}

// A classification that outlives its caller and
// then fails the way a network mount fails cools that mount down.
func TestALateClassificationFailureCoolsTheMountDown(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/"} })
	readComponent = func(path string) (string, bool, error) {
		if path == "/srv/flaky" {
			time.Sleep(100 * time.Millisecond)
			return "", false, &os.PathError{Op: "lstat", Path: path, Err: syscall.EIO}
		}
		return "", false, nil
	}
	resolveMediaPath = func(root, relative string) (string, error) { return filepath.Join(root, relative), nil }
	t.Cleanup(func() {
		resetMediaPathResolverForTest(t)
		readComponent, resolveMediaPath = readLinkInPlace, safeMediaPath
	})
	if _, err := lookupWithin("/srv/flaky/library", 20*time.Millisecond); err == nil {
		t.Fatal("a lookup behind a slow component answered within 20 ms")
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mediaPathResolver.mutex.Lock()
		total := mediaPathResolver.total
		mediaPathResolver.mutex.Unlock()
		if total == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the classification never returned")
		}
	}
	if _, err := lookupWithin("/srv/flaky/library", time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("lookup after the classification failed with EIO = %v; want the mount cooling down", err)
	}
}

// A failure resolving the path that is the mount's
// (I/O error, timed out, stale handle) defers the file instead of failing it.
func TestAPathLookupNetworkErrorDefers(t *testing.T) {
	resetMediaPathResolverForTest(t)
	resolveMediaPath = func(root, relative string) (string, error) {
		return "", &os.PathError{Op: "lstat", Path: filepath.Join(root, relative), Err: syscall.ESTALE}
	}
	t.Cleanup(func() { resolveMediaPath = safeMediaPath; resetMediaPathResolverForTest(t) })
	config := Config{Path: fakeProbe(t, "exit 1"), Timeout: time.Second}
	for _, blob := range []string{"probe", "inspection"} {
		resetMediaPathResolverForTest(t)
		work := storage.InspectionWork{BlobID: blob, Locations: []storage.InspectionLocation{
			{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}}
		if blob == "probe" {
			var deferred ProbeDeferredError
			if err := probeOnce(t, config, work); !errors.As(err, &deferred) {
				t.Fatalf("probe whose path lookup failed with ESTALE = %v; want a deferral", err)
			}
			continue
		}
		repository := inspectOnce(t, config, work)
		repository.mutex.Lock()
		failed, deferrals := len(repository.failed), len(repository.deferrals)
		repository.mutex.Unlock()
		if failed != 0 || deferrals != 1 {
			t.Fatalf("inspection whose path lookup failed with ESTALE: failed %d, deferred %d; want deferred",
				failed, deferrals)
		}
	}
}

// The first round without FFprobe claims one file,
// however many workers there are.
func TestTheFirstRoundWithoutFFprobeClaimsOneFile(t *testing.T) {
	resetMediaPathResolverForTest(t)
	dir := mediaDirectory(t)
	var works []storage.InspectionWork
	for _, blob := range []string{"one", "two", "three", "four", "five"} {
		works = append(works, storage.InspectionWork{BlobID: blob, Locations: []storage.InspectionLocation{
			{SourceRoot: dir, RelativePath: "video.mp4"}}})
	}
	repository := &stallRepository{works: works}
	service := New(repository, Config{Path: filepath.Join(t.TempDir(), "no-ffprobe"), Concurrency: 3,
		Timeout: time.Second, PollInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = service.Close() })
	service.Notify()
	time.Sleep(300 * time.Millisecond)
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	if len(repository.deferrals) != 1 || len(repository.works) != 4 {
		t.Fatalf("first round without FFprobe deferred %d and left %d; want one claimed", len(repository.deferrals),
			len(repository.works))
	}
}

// When FFprobe is found again, the inspections it
// held are claimable at once, whatever their retry time said.
func TestRestoringFFprobeReleasesHeldInspections(t *testing.T) {
	resetMediaPathResolverForTest(t)
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Held"})
	if err != nil {
		t.Fatal(err)
	}
	dir := mediaDirectory(t)
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "video.mp4", SHA256: strings.Repeat("d", 64), Size: 18, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	code := func() string {
		var value sql.NullString
		if err := raw.QueryRowContext(ctx, `SELECT error_code FROM media_inspections`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value.String
	}
	probe := filepath.Join(t.TempDir(), "ffprobe")
	service := New(database, Config{Path: probe, Timeout: time.Second, Concurrency: 1,
		PollInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = service.Close() })
	service.Notify()
	for deadline := time.Now().Add(3 * time.Second); code() != "ffprobe_unavailable"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the file was never held for FFprobe")
		}
	}
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); code() == "ffprobe_unavailable"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the held file was not claimed once FFprobe was back")
		}
	}
}

// When FFprobe is present at startup, the
// inspections a previous run held for it are claimable at once.
func TestFFprobePresentAtStartupReleasesHeldInspections(t *testing.T) {
	resetMediaPathResolverForTest(t)
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Held"})
	if err != nil {
		t.Fatal(err)
	}
	dir := mediaDirectory(t)
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "video.mp4", SHA256: strings.Repeat("8", 64), Size: 18, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	// A previous run held it for FFprobe, for hours.
	work, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.DeferInspection(ctx, work.BlobID, storage.InspectionDeferral{Code: "ffprobe_unavailable",
		Until: time.Now().Add(6 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	code := func() string {
		var value sql.NullString
		if err := raw.QueryRowContext(ctx, `SELECT error_code FROM media_inspections`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value.String
	}
	service := New(database, Config{Path: fakeProbe(t, "exit 1"), Timeout: time.Second, Concurrency: 1,
		PollInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = service.Close() })
	for deadline := time.Now().Add(3 * time.Second); code() == "ffprobe_unavailable"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a file held for FFprobe was not claimed by a run that has FFprobe")
		}
	}
}

// Polling an empty queue while FFprobe is missing
// spends no round: the first file found later waits only the first round.
func TestAnEmptyQueueWithoutFFprobeSpendsNoRound(t *testing.T) {
	resetMediaPathResolverForTest(t)
	now := time.Now()
	mediaPathResolver.mutex.Lock()
	mediaPathResolver.now = func() time.Time { return now }
	mediaPathResolver.mutex.Unlock()
	repository := &stallRepository{}
	service := New(repository, Config{Path: filepath.Join(t.TempDir(), "no-ffprobe"), Concurrency: 1,
		Timeout: time.Second, PollInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = service.Close() })
	time.Sleep(200 * time.Millisecond) // many idle polls
	repository.mutex.Lock()
	repository.works = append(repository.works, storage.InspectionWork{BlobID: "late",
		Locations: []storage.InspectionLocation{{SourceRoot: mediaDirectory(t), RelativePath: "video.mp4"}}})
	repository.mutex.Unlock()
	service.Notify()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		repository.mutex.Lock()
		deferrals := append([]storage.InspectionDeferral(nil), repository.deferrals...)
		repository.mutex.Unlock()
		if len(deferrals) == 1 {
			if wait := deferrals[0].Until.Sub(now); wait != 3*time.Minute {
				t.Fatalf("the first file after idle polls waits %s; want the first round's 3 minutes", wait)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("idle polls without FFprobe held back the first file found later")
		}
	}
}

// A network-mount error while a healthy lookup
// learns its links cools that mount down.
func TestANetworkErrorWhileLearningLinksCoolsTheMountDown(t *testing.T) {
	useMountTable(t, func() []string { return []string{"/"} })
	var mutex sync.Mutex
	reads := 0
	readComponent = func(path string) (string, bool, error) {
		if path != "/srv/learn" {
			return "", false, nil
		}
		mutex.Lock()
		defer mutex.Unlock()
		reads++
		if reads > 1 { // the classification reads it first; the learning walk fails
			return "", false, &os.PathError{Op: "lstat", Path: path, Err: syscall.EIO}
		}
		return "", false, nil
	}
	resolveMediaPath = func(root, relative string) (string, error) { return filepath.Join(root, relative), nil }
	t.Cleanup(func() {
		resetMediaPathResolverForTest(t)
		readComponent, resolveMediaPath = readLinkInPlace, safeMediaPath
	})
	if _, err := lookupWithin("/srv/learn/library", time.Second); err == nil {
		t.Fatal("a lookup whose link learning failed with EIO succeeded")
	}
	if _, err := lookupWithin("/srv/learn/library", time.Second); !errors.Is(err, errMountStalled) {
		t.Fatalf("the next lookup = %v; want the mount cooling down", err)
	}
}
