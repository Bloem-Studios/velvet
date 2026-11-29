package metadata_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// nextPHashRecipe stands in for a future Stash recipe; it is never shipped.
var nextPHashRecipe = storage.PHashRecipe{AlgorithmVersion: "stash-v9.99.0-transition-test-v2",
	GeneratorVersion: "stash-video-phash-transition-test-v2"}

// seedPHashTransitionScene stores one scene over three blobs that each have
// OSHash and MD5: "old" holds only the shipped pHash, "both" holds the shipped
// and the next recipe's pHash, and "new" holds only the next recipe's.
func seedPHashTransitionScene(t *testing.T) (*storage.Database, string) {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "pHash transition"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	now := time.Now().UTC()
	names := []string{"old", "both", "new"}
	files := []storage.ObservedFile{}
	for index, name := range names {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: name + ".mp4", SHA256: fmt.Sprintf("%064x", index+1), Size: 100, ModifiedAt: now,
			ObservedAt: now, Fingerprints: []storage.MediaFingerprintInput{
				{Algorithm: storage.FingerprintOSHash, AlgorithmVersion: storage.FingerprintOSHashVersion,
					Value: fmt.Sprintf("%016x", index+1)},
				{Algorithm: storage.FingerprintMD5, AlgorithmVersion: storage.FingerprintMD5Version,
					Value: fmt.Sprintf("%032x", index+1)},
			}})
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		t.Fatalf("observe files: %v", err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != len(names) {
		t.Fatalf("list locations = %d, %v", len(locations), err)
	}
	renditions := []storage.CreateRenditionParams{}
	for _, location := range locations {
		name := location.RelativePath[:len(location.RelativePath)-len(".mp4")]
		old := storage.MediaFingerprintInput{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: storage.FingerprintPHashVersion, Value: "0abc000000000" + map[string]string{
				"old": "001", "both": "002", "new": "003"}[name], DurationMS: 60_000}
		next := storage.MediaFingerprintInput{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: nextPHashRecipe.AlgorithmVersion, Value: "fed000000000000" + map[string]string{
				"old": "1", "both": "2", "new": "3"}[name], DurationMS: 60_000}
		inputs := map[string][]storage.MediaFingerprintInput{"old": {old}, "both": {old, next}, "new": {next}}[name]
		if err := database.UpsertMediaFingerprints(ctx, location.BlobID, inputs); err != nil {
			t.Fatalf("store %s pHash: %v", name, err)
		}
		renditions = append(renditions, storage.CreateRenditionParams{BlobID: location.BlobID, Label: name})
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Transition", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native", Renditions: renditions}}}}})
	if err != nil {
		t.Fatalf("create scene: %v", err)
	}
	return database, graph.Scene.ID
}

// pluginGroupsByBlob runs the plugin provider once and returns the groups it
// received keyed by the blob each group came from.
func pluginGroupsByBlob(t *testing.T, database *storage.Database, sceneID string) map[string][]extensions.MetadataFetchFingerprint {
	t.Helper()
	stub := pluginRepository()
	stub.provider.IncludeFingerprints = true
	stub.entity.Entity.ID = sceneID
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeNoMatch}
	service := metadata.New(storedFingerprintRepository{providerRepositoryStub: stub, database: database},
		metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, _ = service.Run(context.Background(), "provider-1", sceneID, "operator-1")
	if len(plugins.calls) != 1 {
		t.Fatalf("plugin was invoked %d times", len(plugins.calls))
	}
	// Each blob's OSHash is its seed index, so a group's OSHash names its blob.
	byOSHash := map[string]string{}
	for index, name := range []string{"old", "both", "new"} {
		byOSHash[fmt.Sprintf("%016x", index+1)] = name
	}
	result := map[string][]extensions.MetadataFetchFingerprint{}
	for _, group := range plugins.calls[0].Request.Entity.Fingerprints {
		for _, hash := range group {
			if name, found := byOSHash[hash.Hash]; found && hash.Algorithm == "OSHASH" {
				result[name] = group
			}
		}
	}
	if len(result) != len(plugins.calls[0].Request.Entity.Fingerprints) {
		t.Fatalf("groups %v did not each come from one blob", plugins.calls[0].Request.Entity.Fingerprints)
	}
	return result
}

func byteHashes(index int) []extensions.MetadataFetchFingerprint {
	return []extensions.MetadataFetchFingerprint{{Hash: fmt.Sprintf("%032x", index), Algorithm: "MD5"},
		{Hash: fmt.Sprintf("%016x", index), Algorithm: "OSHASH"}}
}

func withPHash(group []extensions.MetadataFetchFingerprint, value string) []extensions.MetadataFetchFingerprint {
	return append(slices.Clone(group), extensions.MetadataFetchFingerprint{Hash: value, Algorithm: "PHASH"})
}

func TestProviderReceivesTheNewestPHashEachBlobHasDuringATransition(t *testing.T) {
	database, sceneID := seedPHashTransitionScene(t)
	// Provider pHashes drop leading zeroes, as Stash does.
	oldOnly := withPHash(byteHashes(1), "abc000000000001")

	shipped := pluginGroupsByBlob(t, database, sceneID)
	want := map[string][]extensions.MetadataFetchFingerprint{
		"old": oldOnly, "both": withPHash(byteHashes(2), "abc000000000002"), "new": byteHashes(3)}
	assertGroups(t, "shipped recipe", shipped, want)

	storage.OverridePHashRecipesForTest(t, nextPHashRecipe, storage.PHashRecipe{
		AlgorithmVersion: storage.FingerprintPHashVersion, GeneratorVersion: "stash-video-phash-v1"})
	transition := pluginGroupsByBlob(t, database, sceneID)
	assertGroups(t, "transition", transition, map[string][]extensions.MetadataFetchFingerprint{
		// The old-only blob's request is exactly what the shipped recipe sent.
		"old":  shipped["old"],
		"both": withPHash(byteHashes(2), "fed0000000000002"),
		"new":  withPHash(byteHashes(3), "fed0000000000003")})

	storage.OverridePHashRecipesForTest(t, storage.PHashRecipe{
		AlgorithmVersion: storage.FingerprintPHashVersion, GeneratorVersion: "stash-video-phash-v1"})
	assertGroups(t, "rollback", pluginGroupsByBlob(t, database, sceneID), want)
}

func assertGroups(t *testing.T, phase string, got, want map[string][]extensions.MetadataFetchFingerprint) {
	t.Helper()
	for name, group := range want {
		if !slices.Equal(got[name], group) {
			t.Fatalf("%s: %s blob sent %v, want %v", phase, name, got[name], group)
		}
		phashes := 0
		for _, hash := range got[name] {
			if hash.Algorithm == "PHASH" {
				phashes++
			}
		}
		if phashes > 1 {
			t.Fatalf("%s: %s blob sent %d pHashes", phase, name, phashes)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("%s: groups = %v, want %v", phase, got, want)
	}
}
