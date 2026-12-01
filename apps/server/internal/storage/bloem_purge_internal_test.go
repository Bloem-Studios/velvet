package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bloemPurgeFixture is a library with one source and the files given (path → content letter; the same
// letter is the same blob), each scanned into its own scene per blob.
type bloemPurgeFixture struct {
	library Library
	source  LibrarySource
	scenes  map[string]string // blob letter → scene id
	paths   map[string]string // relative path → location id
}

func newBloemPurgeFixture(t *testing.T, ctx context.Context, database *Database, name string,
	files [][2]string) bloemPurgeFixture {
	t.Helper()
	library, err := database.CreateLibrary(ctx, CreateLibraryParams{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, CreateLibrarySourceParams{
		LibraryID: library.ID, Name: name + " videos", Kind: LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, file := range files {
		if err := database.CommitObservedFiles(ctx, []ObservedFile{{
			LibraryID: library.ID, SourceID: source.ID, RelativePath: file[0],
			SHA256: strings.Repeat(file[1], 64), Size: 1, ModifiedAt: now, ObservedAt: now,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	fixture := bloemPurgeFixture{library: library, source: source, scenes: map[string]string{}, paths: map[string]string{}}
	blobScene := map[string]string{}
	letterOf := map[string]string{}
	for _, file := range files {
		letterOf[file[0]] = file[1]
	}
	for _, location := range locations {
		fixture.paths[location.RelativePath] = location.ID
		if _, done := blobScene[location.BlobID]; done {
			continue
		}
		graph, err := database.CreateCanonicalSceneGraph(ctx, CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: location.RelativePath,
			Editions: []CreateEditionParams{{Name: location.RelativePath,
				Presentations: []CreatePresentationParams{{
					Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable",
					FlatViewMode: "native", Renditions: []CreateRenditionParams{{
						BlobID: location.BlobID, Label: location.RelativePath,
					}},
				}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		presentation := graph.Editions[0].Presentations[0]
		if _, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO scanner_renditions
			(library_id,blob_id,scene_id,presentation_id,rendition_id,managed,created_at,updated_at)
			VALUES (?,?,?,?,?,?,?,?)`), library.ID, location.BlobID, graph.Scene.ID,
			presentation.Presentation.ID, presentation.Renditions[0].Rendition.ID, true, formatTime(now),
			formatTime(now)); err != nil {
			t.Fatal(err)
		}
		blobScene[location.BlobID] = graph.Scene.ID
		fixture.scenes[letterOf[location.RelativePath]] = graph.Scene.ID
	}
	return fixture
}

func (fixture bloemPurgeFixture) markMissing(t *testing.T, ctx context.Context, database *Database, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE file_locations SET available=FALSE WHERE id=?`),
			fixture.paths[path]); err != nil {
			t.Fatal(err)
		}
	}
}

func bloemSceneExists(t *testing.T, ctx context.Context, database *Database, id string) bool {
	t.Helper()
	var exists bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scenes WHERE id=?)`), id).
		Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func TestBloemPurgeMissingFilesRemovesOnlyMissingAndOrphanedScenes(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// a: only file missing (scene goes). b: one copy kept, one missing (scene stays). c: untouched.
	movies := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{
		{"import/a.mkv", "a"}, {"softcore/b.mkv", "b"}, {"import/b.mkv", "b"}, {"softcore/c.mkv", "c"},
	})
	movies.markMissing(t, ctx, database, "import/a.mkv", "import/b.mkv")
	// Another library's missing file is not this purge's business.
	other := newBloemPurgeFixture(t, ctx, database, "Other", [][2]string{{"x.mkv", "x"}})
	other.markMissing(t, ctx, database, "x.mkv")

	preview, err := database.BloemPreviewMissingFiles(ctx, movies.library.ID)
	if err != nil || preview != (BloemMissingFiles{Locations: 2, Scenes: 1}) {
		t.Fatalf("preview = %+v, %v; want 2 locations, 1 scene", preview, err)
	}
	before, err := database.BloemLibrarySceneCount(ctx, movies.library.ID)
	if err != nil || before != 3 {
		t.Fatalf("scenes before = %d, %v", before, err)
	}

	removed, err := database.BloemPurgeMissingFiles(ctx, movies.library.ID, 1000)
	if err != nil || removed != 2 {
		t.Fatalf("purge removed %d, %v; want 2", removed, err)
	}
	if bloemSceneExists(t, ctx, database, movies.scenes["a"]) {
		t.Error("the scene whose only file is missing is still there")
	}
	for _, letter := range []string{"b", "c"} {
		if !bloemSceneExists(t, ctx, database, movies.scenes[letter]) {
			t.Errorf("scene %s with an available file was deleted", letter)
		}
	}
	if !bloemSceneExists(t, ctx, database, other.scenes["x"]) {
		t.Error("another library's scene was deleted")
	}
	after, _ := database.BloemPreviewMissingFiles(ctx, movies.library.ID)
	if after != (BloemMissingFiles{}) {
		t.Errorf("after the purge the preview is %+v, want nothing left", after)
	}
	otherPreview, _ := database.BloemPreviewMissingFiles(ctx, other.library.ID)
	if otherPreview.Locations != 1 {
		t.Errorf("the other library's missing file was touched: %+v", otherPreview)
	}
	// Run again: nothing to do.
	if again, err := database.BloemPurgeMissingFiles(ctx, movies.library.ID, 1000); err != nil || again != 0 {
		t.Errorf("second purge removed %d, %v", again, err)
	}
}

func TestBloemPurgeMissingFilesHonoursLimit(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"a.mkv", "a"}, {"b.mkv", "b"}, {"c.mkv", "c"}})
	lib.markMissing(t, ctx, database, "a.mkv", "b.mkv", "c.mkv")
	if removed, err := database.BloemPurgeMissingFiles(ctx, lib.library.ID, 2); err != nil || removed != 2 {
		t.Fatalf("removed %d, %v; want 2", removed, err)
	}
	if preview, _ := database.BloemPreviewMissingFiles(ctx, lib.library.ID); preview.Locations != 1 {
		t.Fatalf("left %+v, want 1 location", preview)
	}
}

func openBloemPurgeDatabase(t *testing.T) (context.Context, *Database) {
	t.Helper()
	ctx := context.Background()
	database, err := Open(ctx, Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return ctx, database
}

// completeBloemScan runs a scan job of the library through its states without walking, with counters.
func completeBloemScan(t *testing.T, ctx context.Context, database *Database, libraryID string,
	counters ScanCounters) ScanJob {
	t.Helper()
	job, _, err := database.StartScanJob(ctx, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.MarkScanJobRunning(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteScanJob(ctx, job.ID, libraryID, nil, counters); err != nil {
		t.Fatal(err)
	}
	return job
}

func bloemBlockCodes(check BloemPurgeCheck) []string {
	codes := []string{}
	for _, block := range check.Blocks {
		codes = append(codes, block.Code)
	}
	return codes
}

func requireBloemBlocks(t *testing.T, ctx context.Context, database *Database, libraryID string, want ...string) BloemPurgeCheck {
	t.Helper()
	check, err := database.BloemPurgeCheck(ctx, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	got := bloemBlockCodes(check)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("blocks = %v, want %v (%+v)", got, want, check.Blocks)
	}
	return check
}

func TestBloemPurgeCheckUnknownLibrary(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	missing := "00000000-0000-4000-8000-0000000000ff"
	if _, err := database.BloemPurgeCheck(ctx, missing); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Errorf("check of an unknown library: %v", err)
	}
	if _, err := database.BloemPreviewMissingFiles(ctx, missing); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Errorf("preview of an unknown library: %v", err)
	}
	if _, err := database.BloemPurgeMissingFiles(ctx, missing, 10); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Errorf("purge of an unknown library: %v", err)
	}
}

func TestBloemPurgeCheckScanStates(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"a.mkv", "a"}})
	id := lib.library.ID

	requireBloemBlocks(t, ctx, database, id, BloemPurgeNoCompletedScan)

	queued, _, err := database.StartScanJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id, BloemPurgeScanActive, BloemPurgeNoCompletedScan)
	if err := database.FinishScanJob(ctx, queued.ID, ScanJobFailed, ScanCounters{}, "stopped"); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id, BloemPurgeNoCompletedScan)

	failed := completeBloemScan(t, ctx, database, id, ScanCounters{ObservedFiles: 3, FailedFiles: 1})
	check := requireBloemBlocks(t, ctx, database, id, BloemPurgeScanFailedFiles)
	if check.LastScan == nil || check.LastScan.ID != failed.ID || check.LastScan.Status != "completed" ||
		check.LastScan.ObservedFiles != 3 || check.LastScan.FailedFiles != 1 || check.LastScan.CompletedAt == nil {
		t.Fatalf("last scan = %+v", check.LastScan)
	}

	clean := completeBloemScan(t, ctx, database, id, ScanCounters{ObservedFiles: 1, MissingFiles: 0})
	check = requireBloemBlocks(t, ctx, database, id)
	if check.LastScan.ID != clean.ID || check.FilesNotInCatalog != 0 {
		t.Fatalf("clean check = %+v", check)
	}

	// The source changes (a re-point, a rename): the scan before it no longer counts.
	if _, err := database.UpdateLibrarySource(ctx, lib.source.ID, CreateLibrarySourceParams{LibraryID: id,
		Name: "Renamed", Kind: lib.source.Kind, Locator: lib.source.Locator, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id, BloemPurgeScanBeforeSource)
	completeBloemScan(t, ctx, database, id, ScanCounters{ObservedFiles: 1})
	requireBloemBlocks(t, ctx, database, id)

	// A system-managed source Velvet wrote to after the scan (performer gallery images) does not block while
	// the purge would remove nothing from it, and blocks once it has a missing file.
	system, err := database.CreateLibrarySource(ctx, CreateLibrarySourceParams{LibraryID: id, Name: "Metadata images",
		Kind: LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true, SystemManaged: true})
	if err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id)
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []ObservedFile{{LibraryID: id, SourceID: system.ID,
		RelativePath: "gallery/1.jpg", SHA256: strings.Repeat("s", 64), Size: 1, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE file_locations SET available=? WHERE source_id=?`),
		false, system.ID); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id, BloemPurgeScanBeforeSource)
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE file_locations SET catalog_excluded=? WHERE source_id=?`),
		true, system.ID); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id)

	// A queued path scan (library-change webhook).
	job, _, err := database.CreateJob(ctx, CreateJobParams{LibraryID: id, Type: JobTypePathScan,
		IdempotencyKey: "bloem-purge-path", MaxAttempts: 1, ProgressUnit: "files"})
	if err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id, BloemPurgePathScanActive)
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE operational_jobs SET status=? WHERE id=?`),
		JobSucceeded, job.ID); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id)

	// A scan canceled while verifying whose id is still on inventory: the next scan would resume it.
	stale := completeBloemScan(t, ctx, database, id, ScanCounters{})
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE scan_jobs SET status=?,phase=? WHERE id=?`),
		ScanJobCancelled, ScanPhaseVerifying, stale.ID); err != nil {
		t.Fatal(err)
	}
	// Latest is now canceled too; a newer clean scan follows, but the stale id stays on an inventory row.
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE scan_inventory_entries SET last_scan_id=?
		WHERE library_id=?`), stale.ID, id); err != nil {
		t.Fatal(err)
	}
	completeBloemScan(t, ctx, database, id, ScanCounters{ObservedFiles: 1})
	requireBloemBlocks(t, ctx, database, id, BloemPurgeResumableScan)
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE scan_inventory_entries SET last_scan_id='other'
		WHERE last_scan_id=?`), stale.ID); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id)
}

func TestBloemPurgeCheckLooksOnDisk(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"a.mkv", "a"}, {"sub/b.mkv", "b"}})
	id := lib.library.ID
	completeBloemScan(t, ctx, database, id, ScanCounters{ObservedFiles: 2})
	root := lib.source.Locator
	write := func(path string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Both files are on disk and available; a sidecar and a trashed video are not the check's business.
	write("a.mkv")
	write("sub/b.mkv")
	write("a.nfo")
	write(".velvet-trash/old.mkv")
	requireBloemBlocks(t, ctx, database, id)

	// A file a scan marked missing although it is on disk (the resumed-scan failure).
	lib.markMissing(t, ctx, database, "sub/b.mkv")
	check := requireBloemBlocks(t, ctx, database, id, BloemPurgeFilesNotInCatalog)
	if check.FilesNotInCatalog != 1 || !strings.Contains(check.Blocks[0].Message, "sub/b.mkv") {
		t.Fatalf("check = %+v", check)
	}
	// Excluded by an administrator: not counted.
	if err := database.RemoveFileCatalogMetadata(ctx, id, lib.paths["sub/b.mkv"]); err != nil {
		t.Fatal(err)
	}
	requireBloemBlocks(t, ctx, database, id)

	// A video the scan never saw (a re-point scan that did not walk).
	write("new/c.MP4")
	check = requireBloemBlocks(t, ctx, database, id, BloemPurgeFilesNotInCatalog)
	if check.FilesNotInCatalog != 1 {
		t.Fatalf("check = %+v", check)
	}
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}

	// An unreadable source blocks.
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	check = requireBloemBlocks(t, ctx, database, id, BloemPurgeSourceUnreadable)
	if check.FilesNotInCatalog != -1 {
		t.Fatalf("check = %+v", check)
	}
}

// A scene with two files of different bytes keeps itself and the available file's rendition when the other goes.
func TestBloemPurgeTwoBlobSceneKeepsTheScene(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"softcore/a.mkv", "a"}, {"import/a2.mkv", "b"}})
	sceneA, sceneB := lib.scenes["a"], lib.scenes["b"]
	// Merge b's graph into a's scene the way an identity merge moves media: one scene, two renditions.
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.mergeSceneIdentityTx(ctx, tx, sceneB, sceneA, "bloem-test", "a"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// The merge queued the scene itself; the purge must queue it again.
	if _, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM vr_reevaluation_queue WHERE scene_id=?`),
		sceneA); err != nil {
		t.Fatal(err)
	}
	lib.markMissing(t, ctx, database, "import/a2.mkv")
	preview, err := database.BloemPreviewMissingFiles(ctx, lib.library.ID)
	if err != nil || preview != (BloemMissingFiles{Locations: 1, Scenes: 0}) {
		t.Fatalf("preview = %+v, %v; want 1 location, 0 scenes", preview, err)
	}
	if removed, err := database.BloemPurgeMissingFiles(ctx, lib.library.ID, 10); err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if !bloemSceneExists(t, ctx, database, sceneA) {
		t.Fatal("the scene with an available file was deleted")
	}
	var renditions int
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM editions e
		JOIN presentations p ON p.edition_id=e.id JOIN renditions r ON r.presentation_id=p.id WHERE e.scene_id=?`),
		sceneA).Scan(&renditions); err != nil {
		t.Fatal(err)
	}
	if renditions != 1 {
		t.Fatalf("renditions left = %d, want 1 (the missing file's rendition deleted)", renditions)
	}
	var queued bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM vr_reevaluation_queue
		WHERE scene_id=?)`), sceneA).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if !queued {
		t.Error("the kept scene was not queued for VR re-evaluation")
	}
}

// A merged identity (tombstone) goes with its canonical scene; the scene count shows it, the preview does not.
func TestBloemPurgeDeletesMergedTombstones(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"hd/a.mkv", "a"}, {"hd/b.mkv", "b"},
		{"softcore/c.mkv", "c"}})
	sceneA, sceneB := lib.scenes["a"], lib.scenes["b"]
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.mergeSceneIdentityTx(ctx, tx, sceneB, sceneA, "bloem-test", "ab"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	lib.markMissing(t, ctx, database, "hd/a.mkv", "hd/b.mkv")
	before, _ := database.BloemLibrarySceneCount(ctx, lib.library.ID)
	preview, err := database.BloemPreviewMissingFiles(ctx, lib.library.ID)
	if err != nil || preview != (BloemMissingFiles{Locations: 2, Scenes: 1}) {
		t.Fatalf("preview = %+v, %v; want 2 locations, 1 scene", preview, err)
	}
	if removed, err := database.BloemPurgeMissingFiles(ctx, lib.library.ID, 10); err != nil || removed != 2 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	after, _ := database.BloemLibrarySceneCount(ctx, lib.library.ID)
	if bloemSceneExists(t, ctx, database, sceneA) || bloemSceneExists(t, ctx, database, sceneB) {
		t.Fatal("the canonical scene or its merged identity is still there")
	}
	if !bloemSceneExists(t, ctx, database, lib.scenes["c"]) {
		t.Fatal("an unrelated scene was deleted")
	}
	if before-after != 2 {
		t.Fatalf("scenes %d → %d, want 2 fewer (canonical and tombstone)", before, after)
	}
}

// A location that became available after the list was read is skipped, and a scan that starts stops the purge.
func TestBloemPurgeSkipsRestoredFilesAndStopsForAScan(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"a.mkv", "a"}})
	lib.markMissing(t, ctx, database, "a.mkv")
	if _, _, err := database.StartScanJob(ctx, lib.library.ID); err != nil {
		t.Fatal(err)
	}
	if removed, err := database.BloemPurgeMissingFiles(ctx, lib.library.ID, 10); !errors.Is(err, ErrBloemPurgeScanStarted) ||
		removed != 0 {
		t.Fatalf("purge during a scan removed %d, %v", removed, err)
	}
	if !bloemSceneExists(t, ctx, database, lib.scenes["a"]) {
		t.Fatal("the purge removed a scene while a scan ran")
	}
}
