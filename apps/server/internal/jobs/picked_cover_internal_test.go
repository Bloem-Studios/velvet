package jobs

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/coverpick"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// coverParamsRecorder records the thumbnail parameters the walk asks for.
type coverParamsRecorder struct {
	*storage.Database
	mutex  sync.Mutex
	covers []storage.ThumbnailParameters
}

func (recorder *coverParamsRecorder) RequestThumbnail(ctx context.Context, libraryID, blobID, key string,
	params storage.ThumbnailParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	recorder.mutex.Lock()
	recorder.covers = append(recorder.covers, params)
	recorder.mutex.Unlock()
	return recorder.Database.RequestThumbnail(ctx, libraryID, blobID, key, params)
}

// When the gate lets the walk make a last-resort
// frame cover, the frame is picked from candidates across the video, not
// taken at a fixed 20% (which stays the fallback). A person asking for the
// automatic frame cover gets that same picked cover; a person
// asking for a frame (Use current frame) gets exactly that frame, with no
// candidates. About 0.3 s (PostgreSQL fixture, no runner).
func TestTheLastResortCoverIsPickedFromCandidates(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	fixture.addNamedVideo(t, "picked.mp4")
	recorder := &coverParamsRecorder{Database: fixture.database}
	service := newPipelineService(t, recorder, parkedAssetRunner{})
	if err := service.scheduleMissingPresentationAssets(ctx, false); err != nil {
		t.Fatal(err)
	}
	recorder.mutex.Lock()
	covers := append([]storage.ThumbnailParameters(nil), recorder.covers...)
	recorder.mutex.Unlock()
	if len(covers) != 1 {
		t.Fatalf("cover requests = %+v; want one", covers)
	}
	want := coverpick.CandidateTimestamps(60_000)
	if cover := covers[0]; !slices.Equal(cover.PickFromMS, want) || cover.PickDurationMS != 60_000 ||
		cover.TimestampMS != 12_000 || cover.Interactive {
		t.Fatalf("walk cover = %+v; want candidates %v of the 60 s video and the 20%% fallback", cover, want)
	}

	scenes, err := fixture.database.ListScenes(ctx, fixture.library.ID)
	if err != nil || len(scenes) != 1 {
		t.Fatalf("scenes = %+v, %v", scenes, err)
	}
	_, asset, _, _, err := service.StartArtwork(ctx, fixture.library.ID, StartArtworkParams{
		TargetKind: storage.ArtworkTargetScene, TargetID: scenes[0].ID, Role: string(storage.ArtworkRoleCover),
		IdempotencyKey: "cover-person-cover", Actor: "person"})
	if err != nil {
		t.Fatal(err)
	}
	var automatic struct {
		TimestampMS    int64   `json:"timestampMs"`
		PickFromMS     []int64 `json:"pickFromMs"`
		PickDurationMS int64   `json:"pickDurationMs"`
	}
	if err := json.Unmarshal(asset.Parameters, &automatic); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(automatic.PickFromMS, want) || automatic.PickDurationMS != 60_000 ||
		automatic.TimestampMS != 12_000 {
		t.Fatalf("a person's automatic cover request = %s; want the walk's candidates and fallback", asset.Parameters)
	}

	graph, err := fixture.database.GetCanonicalSceneGraph(ctx, scenes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	frame := int64(30_000)
	_, exact, _, _, err := service.StartArtwork(ctx, fixture.library.ID, StartArtworkParams{
		TargetKind: storage.ArtworkTargetScene, TargetID: scenes[0].ID, Role: string(storage.ArtworkRoleCover),
		RenditionID: graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID, TimestampMS: &frame,
		IdempotencyKey: "cover-person-frame", Actor: "person"})
	if err != nil {
		t.Fatal(err)
	}
	var parameters map[string]any
	if err := json.Unmarshal(exact.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	if _, picked := parameters["pickFromMs"]; picked || parameters["timestampMs"] != float64(frame) {
		t.Fatalf("a person's current-frame request = %s; want exactly that frame, no candidates", exact.Parameters)
	}
}
