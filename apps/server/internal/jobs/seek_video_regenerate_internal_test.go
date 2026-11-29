package jobs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// countingParkedRunner records every run and parks it.
type countingParkedRunner struct {
	parkedAssetRunner
	runs *atomic.Int32
}

func (runner countingParkedRunner) Run(ctx context.Context, libraryID, assetID string) (storage.GeneratedAsset, error) {
	runner.runs.Add(1)
	return runner.parkedAssetRunner.Run(ctx, libraryID, assetID)
}

// An administrator's Regenerate of a seek video (the
// generic regenerate route, which marks work interactive) waits in the seek
// video lane behind background admission like the walk's: while background
// processing is paused it does not start.
func TestRegeneratingASeekVideoWaitsForBackgroundAdmission(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, rendition := fixture.addInspectedVideo(t, "vr_180_sbs.mp4", 'a', vrSeekVideoSource)
	if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Paused: true, Mode: "low"}); err != nil {
		t.Fatal(err)
	}
	runs := &atomic.Int32{}
	service := newPipelineService(t, fixture.database, countingParkedRunner{runs: runs})
	asset, first, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID,
		blobOfRendition(t, fixture, scene, rendition), seekVideoKey(rendition),
		storage.SeekAssetParameters{Kind: storage.SeekAssetVideo, RenditionID: rendition})
	if err != nil {
		t.Fatal(err)
	}
	// The earlier attempt failed: an administrator presses Regenerate.
	if err := fixture.database.FailGeneratedAsset(ctx, asset.ID, first.ID, "seek_video_failed", "failed"); err != nil {
		t.Fatal(err)
	}

	_, job, _, err := service.RegenerateThumbnail(ctx, fixture.library.ID, asset.ID, "admin-regenerate")
	if err != nil {
		t.Fatal(err)
	}
	if storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("a seek video regeneration was queued as interactive work: %s", job.RequestJSON)
	}
	if lane := workerLaneForAsset(job, asset); lane != laneSeekVideo {
		t.Fatalf("seek video regeneration lane = %d, want the seek video lane", lane)
	}
	plan := service.planRun(ctx, job)
	if plan.lane.interactive() || plan.admission != admitWhenResourcesAllow || plan.work != processing.Generation {
		t.Fatalf("seek video regeneration run plan = %+v", plan)
	}
	// Even a job marked interactive (an older regeneration) is a seek video lane job.
	marked := job
	marked.RequestJSON = []byte(`{"assetId":"` + asset.ID + `","interactive":true}`)
	if lane := workerLaneForAsset(marked, asset); lane != laneSeekVideo {
		t.Fatalf("an interactive-marked seek video lane = %d", lane)
	}

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if runs.Load() != 0 {
			t.Fatal("a seek video regenerated while processing is paused started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	queued, err := fixture.database.GetJob(ctx, fixture.library.ID, job.ID)
	if err != nil || queued.Status != storage.JobQueued || queued.Attempt != 0 {
		t.Fatalf("regenerated seek video job = %+v, %v; want queued, not started", queued, err)
	}
}
