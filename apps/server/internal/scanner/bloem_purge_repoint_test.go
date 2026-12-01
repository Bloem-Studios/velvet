package scanner

// Bloem: the missing-file purge (storage/bloem_purge.go) against the real scanner: a source re-point, and the
// upstream resume that marks present files missing, which the purge's checks must refuse.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestBloemVideoExtensionsAreScannerMedia(t *testing.T) {
	for _, extension := range storage.BloemVideoExtensions() {
		if !isMediaPath("movie" + extension) {
			t.Errorf("%s is not a scanner media extension", extension)
		}
	}
}

// bloemWriteMedia writes files (relative path → content) under root; equal content is equal bytes.
func bloemWriteMedia(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for relative, content := range files {
		full := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content+" media contents padded to a realistic size"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func bloemOpenMovies(t *testing.T, files map[string]string) (*storage.Database, storage.Library, storage.LibrarySource, string) {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Movies"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bloemWriteMedia(t, root, files)
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Movies", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return database, library, source, root
}

// bloemScan runs one scan of the library to its end, then completes the inspections it queued; it returns the
// scan and how many files it walked.
func bloemScan(t *testing.T, database *storage.Database, libraryID string) (storage.ScanJob, int32) {
	t.Helper()
	service := New(database)
	service.checkpointInterval = 20 * time.Millisecond
	var walked atomic.Int32
	service.beforeNextFile = func() { walked.Add(1) }
	job, _, err := service.Start(context.Background(), libraryID)
	if err != nil {
		t.Fatal(err)
	}
	done := pollScan(t, service, libraryID, job.ID, 5*time.Second, 20*time.Millisecond, "scan did not finish",
		func(current storage.ScanJob) bool {
			return current.Status == storage.ScanJobCompleted || current.Status == storage.ScanJobFailed ||
				current.Status == storage.ScanJobCancelled
		})
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	inspectAll(t, database)
	return done, walked.Load()
}

// bloemSceneByPath maps each location's relative path to its scene (through the scanner's mapping).
func bloemSceneByPath(t *testing.T, database *storage.Database, libraryID string) map[string]string {
	t.Helper()
	rows, err := database.BloemSQL().Query(`SELECT fl.relative_path, COALESCE(sr.scene_id,'') FROM file_locations fl
		LEFT JOIN scanner_renditions sr ON sr.library_id=fl.library_id AND sr.blob_id=fl.blob_id
		WHERE fl.library_id=$1`, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	scenes := map[string]string{}
	for rows.Next() {
		var path, scene string
		if err := rows.Scan(&path, &scene); err != nil {
			t.Fatal(err)
		}
		scenes[path] = scene
	}
	return scenes
}

func bloemSceneExists(t *testing.T, database *storage.Database, id string) bool {
	t.Helper()
	var exists bool
	if err := database.BloemSQL().QueryRow(`SELECT EXISTS (SELECT 1 FROM scenes WHERE id=$1)`, id).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func bloemCheckCodes(t *testing.T, database *storage.Database, libraryID string) (storage.BloemPurgeCheck, string) {
	t.Helper()
	check, err := database.BloemPurgeCheck(context.Background(), libraryID)
	if err != nil {
		t.Fatal(err)
	}
	codes := []string{}
	for _, block := range check.Blocks {
		codes = append(codes, block.Code)
	}
	return check, strings.Join(codes, ",")
}

func bloemRepoint(t *testing.T, database *storage.Database, source storage.LibrarySource, locator string) {
	t.Helper()
	if _, err := database.UpdateLibrarySource(context.Background(), source.ID, storage.CreateLibrarySourceParams{
		LibraryID: source.LibraryID, Name: source.Name, Kind: source.Kind, Locator: locator, Enabled: true}); err != nil {
		t.Fatal(err)
	}
}

// The Softcore split as planned: Movies on xxx/movies is re-pointed to xxx/movies/softcore and scanned; the
// files there keep their scenes, hd- and import-only movies are purged, a softcore movie's import copy goes.
func TestBloemPurgeAfterARepointKeepsTheNewRootsScenes(t *testing.T) {
	ctx := context.Background()
	database, library, source, root := bloemOpenMovies(t, map[string]string{
		"softcore/kept.mkv": "KEPT", "softcore-import/kept.mkv": "KEPT", // same bytes, two copies
		"softcore/only.mkv":          "ONLY",
		"hd/hard.mkv":                "HARD",
		"softcore-import/staged.mkv": "STAGED",
	})
	if scan, _ := bloemScan(t, database, library.ID); scan.Status != storage.ScanJobCompleted {
		t.Fatalf("first scan: %+v", scan)
	}
	before := bloemSceneByPath(t, database, library.ID)
	if _, codes := bloemCheckCodes(t, database, library.ID); codes != "" {
		t.Fatalf("a clean library is blocked: %s", codes)
	}

	bloemRepoint(t, database, source, filepath.Join(root, "softcore"))
	if _, codes := bloemCheckCodes(t, database, library.ID); codes != storage.BloemPurgeScanBeforeSource+","+
		storage.BloemPurgeFilesNotInCatalog {
		t.Fatalf("before the rescan: %s", codes)
	}
	scan, walked := bloemScan(t, database, library.ID)
	if scan.Status != storage.ScanJobCompleted || walked != 2 || scan.Counters.MissingFiles != 5 {
		t.Fatalf("re-point scan: walked %d, %+v", walked, scan)
	}
	after := bloemSceneByPath(t, database, library.ID)
	if after["kept.mkv"] != before["softcore/kept.mkv"] || after["only.mkv"] != before["softcore/only.mkv"] {
		t.Fatalf("the re-point changed scene identity: before %v after %v", before, after)
	}
	check, codes := bloemCheckCodes(t, database, library.ID)
	if codes != "" || check.LastScan.ID != scan.ID {
		t.Fatalf("after the rescan: %s %+v", codes, check)
	}
	preview, err := database.BloemPreviewMissingFiles(ctx, library.ID)
	if err != nil || preview != (storage.BloemMissingFiles{Locations: 5, Scenes: 2}) {
		t.Fatalf("preview %+v %v; want 5 locations, 2 scenes", preview, err)
	}
	beforeCount, _ := database.BloemLibrarySceneCount(ctx, library.ID)
	if removed, err := database.BloemPurgeMissingFiles(ctx, library.ID, 1000); err != nil || removed != 5 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	afterCount, _ := database.BloemLibrarySceneCount(ctx, library.ID)
	if beforeCount != 4 || afterCount != 2 {
		t.Fatalf("scenes %d → %d, want 4 → 2", beforeCount, afterCount)
	}
	for _, path := range []string{"softcore/kept.mkv", "softcore/only.mkv"} {
		if !bloemSceneExists(t, database, before[path]) {
			t.Errorf("%s's scene was deleted", path)
		}
	}
	for _, path := range []string{"hd/hard.mkv", "softcore-import/staged.mkv"} {
		if bloemSceneExists(t, database, before[path]) {
			t.Errorf("%s's scene was kept", path)
		}
	}
	if left, _ := database.BloemPreviewMissingFiles(ctx, library.ID); left != (storage.BloemMissingFiles{}) {
		t.Fatalf("left after the purge: %+v", left)
	}
	// The library stays clean: the next scan walks and finds both files, and nothing is missing.
	if scan, walked := bloemScan(t, database, library.ID); walked != 2 || scan.Counters.MissingFiles != 0 {
		t.Fatalf("scan after the purge: walked %d, %+v", walked, scan)
	}
}

// bloemCancelVerifying changes both files and cancels a scan after it verified one of them, leaving a canceled
// verifying scan that the next scan resumes.
func bloemCancelVerifying(t *testing.T, database *storage.Database, libraryID, root string) {
	t.Helper()
	bloemWriteMedia(t, root, map[string]string{"softcore/first.mp4": "FIRST v2", "softcore/second.mp4": "SECOND v2"})
	cancelScanAfterOneVerifiedFile(t, context.Background(), database, libraryID)
	inspectAll(t, database)
}

// Upstream: a resumed scan leaves the canceled scan's id on the inventory of the file it hashed, so the scan
// after it resumes again, walks nothing, and marks every file missing although both are on disk. The purge
// refuses before that scan (the canceled scan is resumable) and after it (the files are not in the catalog).
func TestBloemPurgeRefusesAroundAResumedScan(t *testing.T) {
	ctx := context.Background()
	database, library, _, root := bloemOpenMovies(t, map[string]string{
		"softcore/first.mp4": "FIRST", "softcore/second.mp4": "SECOND"})
	bloemScan(t, database, library.ID)
	bloemCancelVerifying(t, database, library.ID, root)

	resumed, walked := bloemScan(t, database, library.ID)
	if resumed.Status != storage.ScanJobCompleted || walked != 0 || resumed.Counters.MissingFiles != 0 {
		t.Fatalf("resume: walked %d, %+v", walked, resumed)
	}
	if _, codes := bloemCheckCodes(t, database, library.ID); codes != storage.BloemPurgeResumableScan {
		t.Fatalf("after the resume: %q, want %s", codes, storage.BloemPurgeResumableScan)
	}

	bad, walked := bloemScan(t, database, library.ID)
	if bad.Status != storage.ScanJobCompleted || walked != 0 || bad.Counters.MissingFiles != 2 {
		t.Fatalf("upstream no longer resumes twice (walked %d, %+v); revisit the purge's resumable check", walked, bad)
	}
	preview, _ := database.BloemPreviewMissingFiles(ctx, library.ID)
	if preview.Scenes != 2 {
		t.Fatalf("preview after the bad scan: %+v", preview)
	}
	check, codes := bloemCheckCodes(t, database, library.ID)
	if codes != storage.BloemPurgeFilesNotInCatalog || check.FilesNotInCatalog != 2 {
		t.Fatalf("after the bad scan: %q %+v, want %s for 2 files", codes, check, storage.BloemPurgeFilesNotInCatalog)
	}

	// The next scan walks again and restores both; the purge is then clear with nothing to do.
	if healed, walked := bloemScan(t, database, library.ID); walked != 2 || healed.Counters.MissingFiles != 0 {
		t.Fatalf("healing scan: walked %d, %+v", walked, healed)
	}
	if _, codes := bloemCheckCodes(t, database, library.ID); codes != "" {
		t.Fatalf("after the healing scan: %q", codes)
	}
	if left, _ := database.BloemPreviewMissingFiles(ctx, library.ID); left != (storage.BloemMissingFiles{}) {
		t.Fatalf("missing after the healing scan: %+v", left)
	}
}

// A re-point while a canceled verifying scan can be resumed: the first scan after it resumes under the new root
// instead of walking, so the new paths never get rows and the old ones are marked missing. The purge refuses.
func TestBloemPurgeRefusesARepointScanThatResumed(t *testing.T) {
	database, library, source, root := bloemOpenMovies(t, map[string]string{
		"softcore/first.mp4": "FIRST", "softcore/second.mp4": "SECOND"})
	bloemScan(t, database, library.ID)
	bloemCancelVerifying(t, database, library.ID, root)
	if _, codes := bloemCheckCodes(t, database, library.ID); !strings.Contains(codes, storage.BloemPurgeResumableScan) {
		t.Fatalf("before the re-point: %q", codes)
	}
	bloemRepoint(t, database, source, filepath.Join(root, "softcore"))
	scan, walked := bloemScan(t, database, library.ID)
	if walked != 0 {
		t.Fatalf("upstream walked after the re-point (%d, %+v); revisit this test", walked, scan)
	}
	check, codes := bloemCheckCodes(t, database, library.ID)
	if !strings.Contains(codes, storage.BloemPurgeFilesNotInCatalog) || check.FilesNotInCatalog != 2 {
		t.Fatalf("after the resumed re-point scan: %q %+v", codes, check)
	}
}
