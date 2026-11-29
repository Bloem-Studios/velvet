package storage_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A rename that commits while a backfill batch is between reading a name and
// writing its key keeps the new name's key. The rename
// runs on another connection.
func TestPostgresNameMatchKeyBackfillKeepsARenamesKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database, _ := openPostgresConcurrencyFixture(t, ctx)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Rename race"})
	if err != nil {
		t.Fatal(err)
	}
	entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityStudio, Name: "Old Name"})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.ForgetNameMatchKeysForTest(database); err != nil {
		t.Fatal(err)
	}
	renamed := false
	storage.SetNameMatchKeyPageReadForTest(func(phase string) {
		if phase != "entities" || renamed {
			return
		}
		renamed = true
		name := "New Name"
		if _, err := database.UpdateCatalogEntity(ctx, entity.ID, storage.UpdateCatalogEntityParams{Name: &name}); err != nil {
			t.Errorf("rename during the backfill: %v", err)
		}
	})
	t.Cleanup(func() { storage.SetNameMatchKeyPageReadForTest(nil) })
	if done, err := database.BackfillNameMatchKeys(ctx, 0); !done || err != nil {
		t.Fatalf("backfill = %v %v", done, err)
	}
	if key, err := storage.EntityMatchKeyForTest(database, entity.ID); err != nil || key != "new name" {
		t.Fatalf("match key after a racing rename = %q %v", key, err)
	}
}

// A review of a studio conflict and a scene apply that raises the same
// conflict take the library's identity lock first, then the candidate, so on
// PostgreSQL they wait for each other instead of deadlocking (fix 11).
// The apply is paused while it holds the library lock; the review then
// starts. Before the fix the review locked the candidate and then waited for
// the library, and the released apply's candidate lock closed the cycle.
func TestPostgresSceneLinkReviewAndApplyDoNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	database, raw := openPostgresConcurrencyFixture(t, ctx)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Linking locks"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Media",
		Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene.mp4", SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Size: 1,
		ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("locations = %#v %v", locations, err)
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID,
		Title: "Scene", Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
			Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
			Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "1080p", DurationMS: 60_000}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	scene := graph.Scene.ID
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: library.ID,
		Key: "stashdb", Name: "StashDB", Version: "1", Adapter: storage.MetadataProviderAdapterStashBox,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://stashdb.org/graphql",
		AllowedFields: []string{"external_alias", "studio"}})
	if err != nil {
		t.Fatal(err)
	}
	manual, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityStudio, Name: "Operator Studio"})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetSceneCatalogEntities(ctx, scene, storage.CatalogEntityStudio, []string{manual.ID}); err != nil {
		t.Fatal(err)
	}
	claims := []storage.ProviderMetadataClaim{{Field: "studio",
		ValueJSON: json.RawMessage(`{"id":"remote-studio","name":"Provider Studio"}`), EvidenceJSON: json.RawMessage(`{}`),
		Confidence: 1, Authority: 50, ObservedAt: now}}
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene, claims); err != nil {
		t.Fatal(err)
	}
	items, err := database.ListMetadataMatchCandidates(ctx, provider.ID, scene, storage.MetadataMatchPending, 100)
	if err != nil || len(items) != 1 {
		t.Fatalf("conflict = %#v %v", items, err)
	}

	// The apply pauses right after it takes the library lock.
	release, paused := postgresWriteBarrier(t, ctx, raw, "libraries", "AFTER UPDATE ON libraries FOR EACH STATEMENT")
	applied := make(chan error, 1)
	go func() { applied <- database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene, claims) }()
	applyPID := paused()
	reviewed := make(chan error, 1)
	go func() {
		_, err := database.DecideMetadataMatchCandidate(ctx, storage.MetadataMatchDecisionParams{ProviderID: provider.ID,
			CandidateID: items[0].ID, Decision: storage.MetadataMatchKeep, Actor: "operator"})
		reviewed <- err
	}()
	if postgresCompletedOrBlocked(t, ctx, raw, reviewed, applyPID) {
		t.Fatal("the review finished while the apply held the library lock")
	}
	release()
	awaitPostgresOperation(t, ctx, applied, "apply")
	awaitPostgresOperation(t, ctx, reviewed, "review")
	kept, err := database.ListMetadataMatchCandidates(ctx, provider.ID, scene, storage.MetadataMatchKeepSeparate, 100)
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept = %#v %v", kept, err)
	}
}
