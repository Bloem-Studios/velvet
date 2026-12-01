package jobs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type heavyBackgroundRunner interface {
	HeavyBackgroundMode(context.Context) generatedassets.HeavyBackgroundMode
	HeavyBackgroundBusy() bool
	TryHeavyBackground() (func(), bool)
}

type heavyBackgroundQueue interface {
	HeavyGeneratedAssetJob(context.Context, string) (bool, error)
	ListRunnableGeneratedAssetJobsWithoutHeavy(context.Context, storage.GeneratedAssetJobLane, int) ([]storage.Job, error)
}

func backgroundAssetLane(lane workerLane) bool {
	// Bloem: provider artwork reads one small stored image, not library media, so it is not background
	// media: no preview policy, heavy hold or background CPU budget (bloem_artwork_lane.go).
	return !lane.interactive() && lane != laneSceneOpenAsset && lane != laneViewedPreview &&
		lane != laneBloemProviderArtwork
}

func isBackgroundAssetJob(job storage.Job, lane workerLane) bool {
	if job.Type != storage.JobTypeGeneratedAsset || !backgroundAssetLane(lane) {
		return false
	}
	// Explicit seek-video regenerations share a lane with the backlog.
	var request struct{ Interactive bool }
	_ = json.Unmarshal(job.RequestJSON, &request)
	return !request.Interactive
}

func (service *Service) HeavyBackgroundMode(ctx context.Context) generatedassets.HeavyBackgroundMode {
	if runner, ok := service.generatedAssets.(heavyBackgroundRunner); ok {
		return runner.HeavyBackgroundMode(ctx)
	}
	return generatedassets.HeavyBackgroundNormal
}

func (service *Service) listAssetLane(ctx context.Context, lane storage.GeneratedAssetJobLane, limit int, skipHeavy bool) ([]storage.Job, error) {
	if queue, ok := service.repository.(heavyBackgroundQueue); ok && skipHeavy {
		return queue.ListRunnableGeneratedAssetJobsWithoutHeavy(ctx, lane, limit)
	}
	return service.repository.ListRunnableGeneratedAssetJobs(ctx, lane, limit)
}

// Heavy jobs remain queued with their original age. They never occupy a
// worker or a processing permit while on hold.
func (service *Service) admitHeavyBackground(ctx context.Context, job storage.Job, lane workerLane) (context.Context, func(), bool) {
	noop := func() {}
	runner, runnerOK := service.generatedAssets.(heavyBackgroundRunner)
	queue, queueOK := service.repository.(heavyBackgroundQueue)
	if !runnerOK || !queueOK {
		return ctx, noop, true
	}
	mode := runner.HeavyBackgroundMode(ctx)
	if mode == generatedassets.HeavyBackgroundNormal {
		return ctx, noop, true
	}
	heavy, err := queue.HeavyGeneratedAssetJob(ctx, job.ID)
	if err != nil {
		if ctx.Err() == nil {
			service.deferClaim(job.ID, lane, fmt.Errorf("read heavy generated asset job: %w", err))
		}
		return ctx, noop, false
	}
	if !heavy {
		return ctx, noop, true
	}
	if mode == generatedassets.HeavyBackgroundHeld {
		return ctx, noop, false
	}
	release, ok := runner.TryHeavyBackground()
	return generatedassets.WithHeavyBackgroundPermit(ctx), release, ok
}
