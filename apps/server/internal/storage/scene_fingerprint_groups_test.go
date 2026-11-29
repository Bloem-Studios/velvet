package storage_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// historicalPHashVersion stands in for a superseded pHash recipe: still stored,
// never current.
const historicalPHashVersion = "stash-v0.30.0-exact-v1"

// sceneFingerprintFixtures numbers fixtures so their blob hashes never collide.
var sceneFingerprintFixtures int

type sceneFingerprintFixture struct {
	sceneID string
	// blobIDs are the scene's distinct blobs in blob_id order.
	blobIDs []string
	// historicalOnly is a scene blob whose only fingerprint is non-current.
	historicalOnly string
}

// seedSceneFingerprints builds one scene over blobCount distinct blobs. Every
// blob has current OSHash, MD5 and pHash rows; when historical is set every
// blob also keeps a superseded pHash row. The first blob is referenced by two
// renditions. When historicalOnly is set, one more blob carries nothing but a
// superseded pHash.
func seedSceneFingerprints(t *testing.T, database *storage.Database, name string, blobCount int,
	historical, historicalOnly bool) sceneFingerprintFixture {
	t.Helper()
	ctx := context.Background()
	library := createReconciliationLibrary(t, database, name)
	// Blobs are content-addressed across libraries, so each fixture hashes its
	// own range.
	sceneFingerprintFixtures++
	base := sceneFingerprintFixtures << 16
	source := createReconciliationSource(t, database, library.ID, name, t.TempDir())
	now := time.Now().UTC()
	files := make([]storage.ObservedFile, 0, blobCount+1)
	for index := range blobCount {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: fmt.Sprintf("part-%03d.mp4", index), SHA256: fmt.Sprintf("%064x", base+index+1),
			Size: 100, ModifiedAt: now, ObservedAt: now, Fingerprints: []storage.MediaFingerprintInput{
				{Algorithm: storage.FingerprintOSHash, AlgorithmVersion: storage.FingerprintOSHashVersion,
					Value: fmt.Sprintf("%016x", base+index+1)},
				{Algorithm: storage.FingerprintMD5, AlgorithmVersion: storage.FingerprintMD5Version,
					Value: fmt.Sprintf("%032x", base+index+1)},
			}})
	}
	if historicalOnly {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: "legacy.mp4", SHA256: fmt.Sprintf("%064x", base+0xffff), Size: 100,
			ModifiedAt: now, ObservedAt: now})
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		t.Fatalf("observe fingerprint fixtures: %v", err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != len(files) {
		t.Fatalf("list fixture locations = %d, %v", len(locations), err)
	}
	fixture := sceneFingerprintFixture{}
	renditions := make([]storage.CreateRenditionParams, 0, len(locations)+1)
	for _, location := range locations {
		inputs := []storage.MediaFingerprintInput{{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: historicalPHashVersion, Value: "00000000000000ff", DurationMS: 60_000}}
		if location.RelativePath == "legacy.mp4" {
			fixture.historicalOnly = location.BlobID
		} else {
			fixture.blobIDs = append(fixture.blobIDs, location.BlobID)
			current := storage.MediaFingerprintInput{Algorithm: storage.FingerprintStashVideoPHash,
				AlgorithmVersion: storage.FingerprintPHashVersion, Value: location.BlobID[len(location.BlobID)-12:],
				DurationMS: 60_000}
			if historical {
				inputs = append(inputs, current)
			} else {
				inputs = []storage.MediaFingerprintInput{current}
			}
		}
		if err := database.UpsertMediaFingerprints(ctx, location.BlobID, inputs); err != nil {
			t.Fatalf("upsert fixture pHash: %v", err)
		}
		renditions = append(renditions, storage.CreateRenditionParams{BlobID: location.BlobID, Label: location.RelativePath})
	}
	slices.Sort(fixture.blobIDs)
	// A duplicate rendition of one blob, as an alternate edition would hold.
	duplicate := storage.CreateRenditionParams{BlobID: fixture.blobIDs[0], Label: "Duplicate"}
	presentation := func(values []storage.CreateRenditionParams) []storage.CreatePresentationParams {
		return []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono",
			EyeOrder: "not_applicable", FlatViewMode: "native", Renditions: values}}
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Many parts", Editions: []storage.CreateEditionParams{
			{Name: "Original", Presentations: presentation(renditions)},
			{Name: "Alternate", Presentations: presentation([]storage.CreateRenditionParams{duplicate})},
		}})
	if err != nil {
		t.Fatalf("create multi-blob scene: %v", err)
	}
	fixture.sceneID = graph.Scene.ID
	return fixture
}

// expectedSceneFingerprints is every stored row of the given blobs in blob,
// algorithm, version order.
func expectedSceneFingerprints(t *testing.T, database *storage.Database, blobIDs []string) []storage.MediaFingerprint {
	t.Helper()
	result := []storage.MediaFingerprint{}
	for _, blobID := range blobIDs {
		rows, err := database.ListMediaFingerprints(context.Background(), blobID)
		if err != nil {
			t.Fatalf("list blob fingerprints: %v", err)
		}
		result = append(result, rows...)
	}
	return result
}

func sameFingerprintRows(left, right []storage.MediaFingerprint) bool {
	return slices.EqualFunc(left, right, func(a, b storage.MediaFingerprint) bool {
		return a.BlobID == b.BlobID && a.Algorithm == b.Algorithm && a.AlgorithmVersion == b.AlgorithmVersion &&
			a.Value == b.Value && a.DurationMS == b.DurationMS && a.ObservedAt.Equal(b.ObservedAt)
	})
}

func assertSceneFingerprintGroupsAreComplete(t *testing.T, database *storage.Database) {
	t.Helper()
	ctx := context.Background()

	t.Run("more rows than the limit across fewer blobs", func(t *testing.T) {
		// 20 blobs x 4 rows = 80 rows; 64 rows used to cut the 17th blob and
		// drop every pHash after it.
		fixture := seedSceneFingerprints(t, database, "Rows over limit", 20, true, false)
		got, err := database.ListSceneMediaFingerprints(ctx, fixture.sceneID, 64)
		if err != nil {
			t.Fatalf("list scene fingerprints: %v", err)
		}
		want := expectedSceneFingerprints(t, database, fixture.blobIDs)
		if len(want) != 80 || !sameFingerprintRows(got, want) {
			t.Fatalf("scene fingerprints were not every row of every blob: got %d rows, want %d", len(got), len(want))
		}
	})

	t.Run("more blobs than the limit", func(t *testing.T) {
		fixture := seedSceneFingerprints(t, database, "Blobs over limit", 70, false, true)
		got, err := database.ListSceneMediaFingerprints(ctx, fixture.sceneID, 64)
		if err != nil {
			t.Fatalf("list scene fingerprints: %v", err)
		}
		want := expectedSceneFingerprints(t, database, fixture.blobIDs[:64])
		if !sameFingerprintRows(got, want) {
			t.Fatalf("scene fingerprints were not the first 64 complete blobs: got %d rows, want %d", len(got), len(want))
		}
		blobs := map[string]int{}
		for _, row := range got {
			blobs[row.BlobID]++
		}
		if len(blobs) != 64 {
			t.Fatalf("selected %d blobs, want 64", len(blobs))
		}
		for blobID, count := range blobs {
			if count != 3 {
				t.Fatalf("blob %s returned %d of its 3 fingerprints", blobID, count)
			}
		}
		if _, selected := blobs[fixture.historicalOnly]; selected {
			t.Fatal("a blob with no current fingerprint took a group slot")
		}
		again, err := database.ListSceneMediaFingerprints(ctx, fixture.sceneID, 64)
		if err != nil || !sameFingerprintRows(again, got) {
			t.Fatalf("scene fingerprint page was not stable: %v", err)
		}
	})

	t.Run("a scene that fits is unchanged", func(t *testing.T) {
		// 10 blobs x 3 current rows plus one historical-only blob stays under
		// the old 64-row bound, so the old query returned every row; the new
		// one still returns every row of every blob that can form a group.
		fixture := seedSceneFingerprints(t, database, "Scene that fits", 10, false, true)
		got, err := database.ListSceneMediaFingerprints(ctx, fixture.sceneID, 64)
		if err != nil {
			t.Fatalf("list scene fingerprints: %v", err)
		}
		want := expectedSceneFingerprints(t, database, fixture.blobIDs)
		if !sameFingerprintRows(got, want) {
			t.Fatalf("fitting scene fingerprints changed: got %#v, want %#v", got, want)
		}
	})
}

func TestSceneFingerprintsSelectCompleteBlobGroups(t *testing.T) {
	assertSceneFingerprintGroupsAreComplete(t, openReconciliationDatabase(t))
}

func TestPostgresSceneFingerprintsSelectCompleteBlobGroups(t *testing.T) {
	assertSceneFingerprintGroupsAreComplete(t, openPostgresTestDatabase(t))
}
