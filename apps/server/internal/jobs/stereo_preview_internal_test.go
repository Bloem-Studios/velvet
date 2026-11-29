package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// stereoBacklogRepository lists stereo VR renditions that all need a stereo
// preview, reports active stereo preview jobs, and creates every requested
// asset, recording the stereo requests.
type stereoBacklogRepository struct {
	Repository
	targets     int
	active      int
	unavailable bool
	counts      int
	stereo      []storage.SeekAssetParameters
}

func (repository *stereoBacklogRepository) ListPresentationAssetTargetPage(context.Context,
	storage.PresentationAssetTargetPage) ([]storage.PresentationAssetRepairTarget, string, error) {
	targets := make([]storage.PresentationAssetRepairTarget, repository.targets)
	for index := range targets {
		targets[index] = storage.PresentationAssetRepairTarget{LibraryID: "library", SceneID: fmt.Sprint("scene-", index),
			RenditionID: fmt.Sprint("rendition-", index), BlobID: fmt.Sprint("blob-", index), DurationMS: 600_000,
			NeedsStereoPreview: true}
	}
	return targets, "", nil
}

func (repository *stereoBacklogRepository) CountActiveStereoPreviewJobs(_ context.Context, limit int) (int, error) {
	repository.counts++
	return min(repository.active, limit), nil
}

func (repository *stereoBacklogRepository) RequestSeekAsset(_ context.Context, libraryID, blobID, key string,
	params storage.SeekAssetParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	if params.Kind == storage.SeekAssetStereoPreview {
		if repository.unavailable {
			return storage.GeneratedAsset{}, storage.Job{}, false, storage.ErrStereoPreviewUnavailable
		}
		repository.stereo = append(repository.stereo, params)
	}
	request, _ := json.Marshal(map[string]any{"assetId": key, "interactive": params.Interactive})
	return storage.GeneratedAsset{ID: key, LibraryID: libraryID, BlobID: blobID, Type: string(params.Kind),
		Status: string(storage.GeneratedAssetPending)}, storage.Job{ID: "job-" + key, RequestJSON: request}, true, nil
}

// stoppedService schedules work without starting it: a stopping service
// counts a launch but runs nothing.
func stoppedService(repository Repository, settings StereoPreviewSettings) *Service {
	service := &Service{repository: repository, generatedAssets: idleAssetRunner{}, stopping: true}
	service.SetStereoPreviews(settings)
	return service
}

func TestPresentationWalkDripsStereoPreviewsWithinTheBacklog(t *testing.T) {
	repository := &stereoBacklogRepository{targets: 5, active: 6}
	service := stoppedService(repository, StereoPreviewSettings{EyeSize: 640, CropDegrees: 100, Backlog: 8})
	if err := service.scheduleMissingPresentationAssets(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if repository.counts != 1 || len(repository.stereo) != 2 {
		t.Fatalf("one pass counted the backlog %d times and requested %d stereo previews; want once and 2",
			repository.counts, len(repository.stereo))
	}
	for _, params := range repository.stereo {
		if params.Width != 640 || params.Height != 640 || params.CropDegrees != 100 || params.Interactive ||
			params.DurationMS != 10_000 {
			t.Fatalf("stereo preview request = %+v; want a background 640 px, 100 degree request", params)
		}
	}

	repository = &stereoBacklogRepository{targets: 5, active: 8}
	service = stoppedService(repository, DefaultStereoPreviewSettings())
	if err := service.scheduleMissingPresentationAssets(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(repository.stereo) != 0 {
		t.Fatalf("a full backlog requested %d stereo previews", len(repository.stereo))
	}

	repository = &stereoBacklogRepository{targets: 5}
	service = stoppedService(repository, StereoPreviewSettings{Backlog: 0})
	if err := service.scheduleMissingPresentationAssets(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if repository.counts != 0 || len(repository.stereo) != 0 {
		t.Fatalf("a zero backlog counted %d times and requested %d stereo previews", repository.counts, len(repository.stereo))
	}
}

func TestStereoPreviewTheCatalogCannotCropIsNotAFailure(t *testing.T) {
	repository := &stereoBacklogRepository{targets: 2, unavailable: true}
	service := stoppedService(repository, DefaultStereoPreviewSettings())
	created, scheduled, failed := service.schedulePresentationTargets(context.Background(),
		[]storage.PresentationAssetRepairTarget{{LibraryID: "library", RenditionID: "rendition", BlobID: "blob",
			DurationMS: 60_000, NeedsStereoPreview: true}})
	if failed != nil || scheduled != 1 || created != 2 {
		t.Fatalf("uncroppable stereo layout = %d created, %d scheduled, %v; want the preview and sprite only",
			created, scheduled, failed)
	}
}

func TestStereoPreviewWorkersAreConfigurable(t *testing.T) {
	service := &Service{}
	service.SetStereoPreviewWorkers(3)
	if cap(service.workerPool(laneStereoPreview)) != 3 {
		t.Fatalf("stereo preview workers = %d, want 3", cap(service.workerPool(laneStereoPreview)))
	}
	service.SetStereoPreviewWorkers(0)
	if cap(service.workerPool(laneStereoPreview)) != 1 {
		t.Fatalf("default stereo preview workers = %d, want 1", cap(service.workerPool(laneStereoPreview)))
	}
}

// A stereo preview the walk requests runs at background priority, behind the
// same admission as previews, in its own lane apart from the background
// generated-asset workers, never the interactive lane.
func TestStereoPreviewsRunAtBackgroundPriority(t *testing.T) {
	asset := storage.GeneratedAsset{ID: "asset", Type: string(storage.SeekAssetStereoPreview),
		Parameters: json.RawMessage(`{"renditionId":"r","width":960,"height":480}`)}
	job := storage.Job{ID: "job", RequestJSON: json.RawMessage(`{"assetId":"asset"}`)}
	if lane := workerLaneForAsset(job, asset); lane != laneStereoPreview || lane.interactive() ||
		lane.permitWork() != laneGeneratedAsset.permitWork() {
		t.Fatalf("stereo preview lane = %v, want the background stereo preview lane", lane)
	}
	if lane := storage.AdmissionLane(asset.Type, string(job.RequestJSON), string(asset.Parameters)); lane != storage.AdmissionLaneBackground {
		t.Fatalf("stereo preview admission lane = %q, want background", lane)
	}
}
