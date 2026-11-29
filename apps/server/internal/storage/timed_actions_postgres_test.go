package storage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPostgresTimedActionConcurrentManualAuthority(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	database, raw := openPostgresConcurrencyFixture(t, ctx)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Concurrent timed actions"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Scratch", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sidecar := storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID, RelativePath: "scene.funscript",
		SHA256: strings.Repeat("a", 64), Size: 48, ModifiedAt: now, ObservedAt: now,
		TimedAction: &storage.ObservedTimedAction{Axis: "stroke", DetectedVersion: "1.0", ParseStatus: "playable",
			ParserVersion: "funscript-v1", ActionCount: 2, FirstAtMS: 100, LastAtMS: 500,
			PositionMin: 0, PositionMax: 100, NormalizedActionsJSON: `[{"at":100,"pos":0},{"at":500,"pos":100}]`}}
	manualFile := sidecar
	manualFile.RelativePath, manualFile.SHA256 = "independent.funscript", strings.Repeat("b", 64)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{sidecar, manualFile,
		{LibraryID: library.ID, SourceID: source.ID, RelativePath: "scene.mp4", SHA256: strings.Repeat("c", 64),
			Size: 1024, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	work, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
		DurationMS: 1000, VideoCodec: "h264", Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	scenes, err := database.ListScenes(ctx, library.ID)
	if err != nil || len(scenes) != 1 {
		t.Fatalf("seed scene: %+v %v", scenes, err)
	}
	graph, err := database.GetCanonicalSceneGraph(ctx, scenes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	renditionID := graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID
	tracks, err := database.ListRenditionTimedActions(ctx, library.ID, renditionID)
	if err != nil || len(tracks) != 1 || tracks[0].AssociationMethod != "sidecar" {
		t.Fatalf("seed automatic binding: %+v %v", tracks, err)
	}
	initialAsset := tracks[0].AssetID
	manualLocations, err := database.FindTimedActionLocations(ctx, library.ID, []storage.FileLocationLookup{
		{SourceID: source.ID, RelativePath: manualFile.RelativePath}})
	if err != nil || len(manualLocations) != 1 || manualLocations[0].AssetID == initialAsset {
		t.Fatalf("independent committed manual asset missing: %+v %v", manualLocations, err)
	}
	manualAsset := manualLocations[0].AssetID
	// An ordinary automatic conflict must refresh before introducing manual authority.
	sidecar.SHA256, sidecar.ObservedAt = strings.Repeat("d", 64), now.Add(time.Second)
	sidecar.ModifiedAt = sidecar.ObservedAt
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{sidecar}); err != nil {
		t.Fatal(err)
	}
	tracks, err = database.ListRenditionTimedActions(ctx, library.ID, renditionID)
	if err != nil || len(tracks) != 1 || tracks[0].AssetID == initialAsset ||
		tracks[0].ChecksumSHA256 != sidecar.SHA256 || tracks[0].AssociationMethod != "sidecar" || !tracks[0].Enabled {
		t.Fatalf("ordinary automatic refresh failed: %+v %v", tracks, err)
	}
	sidecar.SHA256, sidecar.ObservedAt = strings.Repeat("e", 64), now.Add(2*time.Second)
	sidecar.ModifiedAt = sidecar.ObservedAt
	release, paused := postgresWriteBarrier(t, ctx, raw, "media_timed_action_bindings",
		"BEFORE INSERT ON media_timed_action_bindings FOR EACH ROW WHEN (NEW.association_method <> 'manual')")
	scanned := make(chan error, 1)
	go func() { scanned <- database.CommitObservedFiles(ctx, []storage.ObservedFile{sidecar}) }()
	scannerPID := paused()
	manual := make(chan error, 1)
	go func() {
		_, err := database.SetTimedActionBinding(ctx, library.ID, renditionID, storage.SetTimedActionBindingParams{
			AssetID: manualAsset, Axis: "stroke", BindingOffsetMS: 42, Enabled: false})
		manual <- err
	}()
	if !postgresCompletedOrBlocked(t, ctx, raw, manual, scannerPID) {
		t.Fatal("manual transaction blocked on paused scanner; adverse interleaving not established")
	}
	awaitPostgresOperation(t, ctx, manual, "manual binding before scanner release")
	t.Log("full manual transaction committed while full scanner transaction was paused after authority read")
	release()
	awaitPostgresOperation(t, ctx, scanned, "scanner observation")
	tracks, err = database.ListRenditionTimedActions(ctx, library.ID, renditionID)
	if err != nil || len(tracks) != 1 || tracks[0].AssetID != manualAsset ||
		tracks[0].AssociationMethod != "manual" || tracks[0].Enabled || tracks[0].BindingOffsetMS != 42 {
		t.Fatalf("both transactions committed but manual authority lost: %+v %v", tracks, err)
	}
	locations, err := database.FindTimedActionLocations(ctx, library.ID, []storage.FileLocationLookup{
		{SourceID: source.ID, RelativePath: sidecar.RelativePath}})
	if err != nil || len(locations) != 1 || locations[0].AssetID == manualAsset ||
		!locations[0].Available || !locations[0].ObservedAt.Equal(sidecar.ObservedAt) {
		t.Fatalf("scanner observation did not commit independently: %+v %v", locations, err)
	}
	// A later explicit operator edit must still be able to select the new asset.
	updated, err := database.SetTimedActionBinding(ctx, library.ID, renditionID, storage.SetTimedActionBindingParams{
		AssetID: locations[0].AssetID, Axis: "stroke", BindingOffsetMS: -12, Enabled: true})
	if err != nil || updated.AssetID != locations[0].AssetID || updated.AssociationMethod != "manual" ||
		!updated.Enabled || updated.BindingOffsetMS != -12 || updated.ChecksumSHA256 != sidecar.SHA256 {
		t.Fatalf("subsequent manual control failed: %+v %v", updated, err)
	}
}
