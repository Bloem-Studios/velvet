package jobs

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// laneRecordingRunner holds every generated asset job until released and
// records how many of each asset type run at once.
type laneRecordingRunner struct {
	database *storage.Database
	release  chan struct{}
	mutex    sync.Mutex
	running  map[string]int
	peak     map[string]int
	started  chan string
}

func (runner *laneRecordingRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	work, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID)
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	assetType := work.Asset.Type
	runner.mutex.Lock()
	runner.running[assetType]++
	runner.peak[assetType] = max(runner.peak[assetType], runner.running[assetType])
	runner.mutex.Unlock()
	runner.started <- assetType
	select {
	case <-runner.release:
	case <-ctx.Done():
	}
	runner.mutex.Lock()
	runner.running[assetType]--
	runner.mutex.Unlock()
	return storage.GeneratedAsset{}, ctx.Err()
}

func (*laneRecordingRunner) Capabilities(context.Context) ([]generatedassets.Capability, error) {
	return nil, nil
}
func (*laneRecordingRunner) FingerprintHardwareReady(context.Context) bool { return false }
func (*laneRecordingRunner) SensedPlaybackEncoder(context.Context) (generatedassets.Capability, bool, error) {
	return generatedassets.Capability{}, false, nil
}
func (*laneRecordingRunner) RecordCapabilityResult(string, bool) {}

// TestStereoPreviewsRunOneAtATimeApartFromTheBackgroundLane queues three
// stereo previews and an ordinary preview. Only one stereo preview runs at a
// time, in its own lane, and the ordinary preview starts while it runs, so
// long stereo encodes never hold the background workers.
func TestStereoPreviewsRunOneAtATimeApartFromTheBackgroundLane(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Lane"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Source", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "vr.mp4", SHA256: strings.Repeat("a", 64), Size: 42, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	locations, _ := database.ListFileLocations(ctx, library.ID)
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID,
		Title: "VR", Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
			Kind: "vr180", Projection: "equirectangular_180", HorizontalFOV: 180, VerticalFOV: 180,
			StereoLayout: "side_by_side", EyeOrder: "left_first", FlatViewMode: "viewport",
			Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "VR", Container: "mp4",
				VideoCodec: "hevc", Width: 4096, Height: 2048, DurationMS: 600_000}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	rendition := graph.Editions[0].Presentations[0].Renditions[0].Rendition

	service, err := New(database)
	if err != nil {
		t.Fatal(err)
	}
	runner := &laneRecordingRunner{database: database, release: make(chan struct{}), running: map[string]int{},
		peak: map[string]int{}, started: make(chan string, 8)}
	service.SetGeneratedAssetRunner(runner)
	t.Cleanup(func() {
		close(runner.release)
		_ = service.Close()
	})
	if cap(service.workerPool(laneStereoPreview)) != 1 || service.workerPool(laneStereoPreview) == service.generatedAssetWorkers {
		t.Fatal("stereo previews do not have their own one-worker lane")
	}
	launch := func(params storage.SeekAssetParameters, key string) {
		t.Helper()
		asset, job, _, err := database.RequestSeekAsset(ctx, library.ID, rendition.BlobID, key, params)
		if err != nil {
			t.Fatal(err)
		}
		service.launchInLane(job, workerLaneForAsset(job, asset))
	}
	for index, eye := range []int64{480, 512, 640} {
		launch(storage.SeekAssetParameters{Kind: storage.SeekAssetStereoPreview, RenditionID: rendition.ID,
			Width: eye, Height: eye, DurationMS: 10_000}, "stereo-"+string(rune('a'+index)))
	}
	launch(storage.SeekAssetParameters{Kind: storage.SeekAssetPreview, RenditionID: rendition.ID, Width: 320,
		Height: 180, DurationMS: 10_000}, "preview")

	started := map[string]int{}
	deadline := time.After(5 * time.Second)
	for started[string(storage.SeekAssetPreview)] == 0 || started[string(storage.SeekAssetStereoPreview)] == 0 {
		select {
		case assetType := <-runner.started:
			started[assetType]++
		case <-deadline:
			t.Fatalf("started %v; want a stereo preview and the ordinary preview running together", started)
		}
	}
	// Give the other stereo previews time to start if the lane let them.
	time.Sleep(100 * time.Millisecond)
	runner.mutex.Lock()
	defer runner.mutex.Unlock()
	if runner.peak[string(storage.SeekAssetStereoPreview)] != 1 || runner.running[string(storage.SeekAssetPreview)] != 1 {
		t.Fatalf("peak %v running %v; want one stereo preview at a time beside the ordinary preview",
			runner.peak, runner.running)
	}
}
