package scanner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// unresolvedSourceLibrary is a library whose only source was saved with the
// relative locator "legacy/media".
func unresolvedSourceLibrary(t *testing.T, fixture scanDatabase) storage.Library {
	t.Helper()
	ctx := context.Background()
	library, err := fixture.db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := fixture.db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: "/placeholder/legacy", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.raw.ExecContext(ctx, fixture.bind(`UPDATE library_sources SET locator = ?,
		locator_hash = ? WHERE id = ?`), "legacy/media", "legacy-relative", source.ID); err != nil {
		t.Fatal(err)
	}
	return library
}

// A scan of a source saved with a relative locator
// touches nothing on disk: with the working directory holding a matching
// folder, it catalogs nothing and reports the source as unresolved.
func TestAScanOfAnUnresolvedSourceCatalogsNothing(t *testing.T) {
	withScanDatabase(t, func(t *testing.T, fixture scanDatabase) {
		ctx := context.Background()
		library := unresolvedSourceLibrary(t, fixture)
		legacyWorkingDirectory(t)
		service := New(fixture.db)
		t.Cleanup(func() { _ = service.Close() })
		job, _, err := service.Start(ctx, library.ID)
		if err != nil {
			t.Fatalf("start scan: %v", err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if job, err = service.Get(ctx, library.ID, job.ID); err != nil {
				t.Fatal(err)
			}
			if job.Status == storage.ScanJobCompleted || job.Status == storage.ScanJobFailed ||
				job.Status == storage.ScanJobCancelled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("scan did not finish: %#v", job)
			}
		}
		var unresolved bool
		for _, sourceError := range job.SourceErrors {
			unresolved = unresolved || sourceError.Code == "source_locator_unresolved"
		}
		if !unresolved {
			t.Fatalf("scan source errors %#v; want the source reported unresolved", job.SourceErrors)
		}
		var locations int
		if err := fixture.raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_locations`).Scan(&locations); err != nil {
			t.Fatal(err)
		}
		if locations != 0 {
			t.Fatalf("catalogued %d files for an unresolved source", locations)
		}
	})
}

// A path scan never matches a path to a source
// saved with a relative locator, even when the working directory's
// "legacy/media" is a link to the directory the path is in.
func TestAPathScanNeverMatchesAnUnresolvedSource(t *testing.T) {
	withScanDatabase(t, func(t *testing.T, fixture scanDatabase) {
		library := unresolvedSourceLibrary(t, fixture)
		base := legacyWorkingDirectory(t)
		real := filepath.Join(base, "real")
		if err := os.MkdirAll(real, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(real, "video.mp4"), []byte("unrelated"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(base, "legacy", "media")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(base, "legacy", "media")); err != nil {
			t.Fatal(err)
		}
		service := New(fixture.db)
		t.Cleanup(func() { _ = service.Close() })
		if _, _, err := service.resolvePathSource(context.Background(), library.ID,
			filepath.Join(real, "video.mp4")); !errors.Is(err, ErrPathOutsideSources) {
			t.Fatalf("path the working directory's link leads to = %v; want it outside every source", err)
		}
	})
}
