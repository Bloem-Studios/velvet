package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// bloemPurgeFixture is a library with one source and the files given (path → content letter; the same
// letter is the same blob), each scanned into its own scene per blob.
type bloemPurgeFixture struct {
	library Library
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
	fixture := bloemPurgeFixture{library: library, scenes: map[string]string{}, paths: map[string]string{}}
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

func TestBloemPurgeUnknownLibraryAndActiveScan(t *testing.T) {
	ctx := context.Background()
	database, err := Open(ctx, Config{DSN: testDSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	missing := "00000000-0000-4000-8000-0000000000ff"
	if _, err := database.BloemPreviewMissingFiles(ctx, missing); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Errorf("preview of an unknown library: %v", err)
	}
	if _, err := database.BloemPurgeMissingFiles(ctx, missing, 10); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Errorf("purge of an unknown library: %v", err)
	}
	lib := newBloemPurgeFixture(t, ctx, database, "Movies", [][2]string{{"a.mkv", "a"}})
	if active, err := database.BloemLibraryScanActive(ctx, lib.library.ID); err != nil || active {
		t.Fatalf("idle library reads as scanning: %v %v", active, err)
	}
	if _, _, err := database.StartScanJob(ctx, lib.library.ID); err != nil {
		t.Fatalf("create scan job: %v", err)
	}
	if active, err := database.BloemLibraryScanActive(ctx, lib.library.ID); err != nil || !active {
		t.Fatalf("queued scan not seen: %v %v", active, err)
	}
}
