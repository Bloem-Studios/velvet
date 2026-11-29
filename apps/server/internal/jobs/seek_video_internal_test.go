package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// addInspectedVideo observes and inspects one video with the given
// inspection and returns its scene, blob and rendition.
func (fixture backfillFixture) addInspectedVideo(t *testing.T, name string, digit byte,
	inspection storage.InspectionResult) (string, string, string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := fixture.database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: fixture.library.ID,
		SourceID: fixture.source.ID, RelativePath: name, SHA256: strings.Repeat(string(digit), 64), Size: 100,
		ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	pending, err := fixture.database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inspection.BlobID = pending.BlobID
	if err := fixture.database.CompleteInspection(ctx, inspection); err != nil {
		t.Fatal(err)
	}
	page, err := fixture.database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: fixture.library.ID, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	for _, scene := range page.Items {
		graph, err := fixture.database.GetCanonicalSceneGraph(ctx, scene.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, edition := range graph.Editions {
			for _, presentation := range edition.Presentations {
				for _, rendition := range presentation.Renditions {
					if rendition.Rendition.BlobID == pending.BlobID {
						return scene.ID, rendition.Rendition.BlobID, rendition.Rendition.ID
					}
				}
			}
		}
	}
	t.Fatalf("no rendition for %s", name)
	return "", "", ""
}

var (
	vrSeekVideoSource = storage.InspectionResult{Container: "mp4", VideoCodec: "hevc", Width: 8192, Height: 4096,
		DurationMS: 600_000, Projection: "equirectangular_180", StereoMode: "side_by_side"}
	flatSeekVideoSource = storage.InspectionResult{Container: "mp4", VideoCodec: "h264", Width: 1920, Height: 1080,
		DurationMS: 300_000}
)

// The walk requests VR seek videos and leaves flat ones to on-demand requests.
func TestSeekVideoWalkRequestsVRFirstAndFlatOnlyOnDemand(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	_, _, vrRendition := fixture.addInspectedVideo(t, "vr_180_sbs.mp4", 'a', vrSeekVideoSource)
	flatScene, _, flatRendition := fixture.addInspectedVideo(t, "flat.mp4", 'b', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})

	if err := service.scheduleMissingSeekVideos(ctx, false); err != nil {
		t.Fatal(err)
	}
	renditions := func() map[string]bool {
		result := map[string]bool{}
		assets, err := fixture.database.ListGeneratedAssets(ctx, fixture.library.ID, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, asset := range assets {
			if asset.Type == string(storage.SeekAssetVideo) {
				result[seekVideoRenditionOf(asset)] = true
			}
		}
		return result
	}
	if got := renditions(); len(got) != 1 || !got[vrRendition] {
		t.Fatalf("walk requested %v, want only the VR rendition", got)
	}
	if err := service.RequestSeekVideo(ctx, flatScene, flatRendition); err != nil {
		t.Fatal(err)
	}
	if err := service.RequestSeekVideo(ctx, flatScene, flatRendition); err != nil {
		t.Fatal(err)
	}
	if got := renditions(); len(got) != 2 || !got[flatRendition] {
		t.Fatalf("on-demand flat request = %v", got)
	}
	assets, err := fixture.database.ListGeneratedAssets(ctx, fixture.library.ID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, asset := range assets {
		if asset.Type == string(storage.SeekAssetVideo) {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("seek video assets = %d; a repeated on-demand request duplicated work", count)
	}
	if err := service.RequestSeekVideo(ctx, "00000000-0000-4000-8000-000000000000", flatRendition); err == nil {
		t.Fatal("a rendition was requested through another scene")
	}
}

// A seek video runs in its own small lane behind background
// admission and a generation permit, never in an interactive (playback-facing) lane.
func TestSeekVideoJobsWaitForAdmissionInTheirOwnSmallLane(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, rendition := fixture.addInspectedVideo(t, "vr_180_sbs.mp4", 'a', vrSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})
	if cap(service.workerPool(laneSeekVideo)) != DefaultSeekVideoWorkers || DefaultSeekVideoWorkers != 1 {
		t.Fatalf("seek video lane holds %d workers", cap(service.workerPool(laneSeekVideo)))
	}
	service.SetSeekVideoWorkers(99)
	if cap(service.workerPool(laneSeekVideo)) != DefaultSeekVideoWorkers {
		t.Fatal("an out-of-range seek video worker count was accepted")
	}
	service.SetSeekVideoWorkers(2)
	if cap(service.workerPool(laneSeekVideo)) != 2 {
		t.Fatal("seek video workers were not configurable")
	}
	asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blobOfRendition(t, fixture, scene, rendition),
		seekVideoKey(rendition), storage.SeekAssetParameters{Kind: storage.SeekAssetVideo, RenditionID: rendition})
	if err != nil {
		t.Fatal(err)
	}
	if lane := workerLaneForAsset(job, asset); lane != laneSeekVideo {
		t.Fatalf("seek video lane = %d", lane)
	}
	plan := service.planRun(ctx, job)
	if plan.lane != laneSeekVideo || plan.lane.interactive() || plan.admission != admitWhenResourcesAllow ||
		plan.work != processing.Generation {
		t.Fatalf("seek video run plan = %+v", plan)
	}
	for _, other := range []workerLane{laneGeneratedAsset, laneSprite, laneInteractiveAsset} {
		if service.workerPool(other) == service.workerPool(laneSeekVideo) {
			t.Fatalf("seek video lane shares a pool with lane %d", other)
		}
	}
}

func seekVideoRenditionOf(asset storage.GeneratedAsset) string {
	marker := `"renditionId":"`
	parameters := string(asset.Parameters)
	start := strings.Index(parameters, marker)
	if start < 0 {
		return ""
	}
	parameters = parameters[start+len(marker):]
	return parameters[:strings.Index(parameters, `"`)]
}

func blobOfRendition(t *testing.T, fixture backfillFixture, sceneID, renditionID string) string {
	t.Helper()
	resolved, err := fixture.database.ResolveSeekVideoRendition(context.Background(), sceneID, renditionID)
	if err != nil {
		t.Fatal(err)
	}
	return resolved.BlobID
}
