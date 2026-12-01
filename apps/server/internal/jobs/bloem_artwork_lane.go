package jobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Bloem: provider artwork has its own lane.
//
// Provider artwork (scene covers, performer portraits, studio logos made from a metadata provider's
// image) takes about 50 ms a thumbnail. In the background generated-asset lane it waited behind
// video work: the lane offers its view-priority jobs first (399 previews and sprites a viewer had
// scrolled past, on CT192 2026-12-01), each taking seconds and Generation permits the scan's hashing
// competes for, so the lane's launches stayed full and provider artwork got a turn a minute. It now
// runs in laneBloemProviderArtwork, with its own workers, launched by a loop that offers its oldest
// queued jobs (scene covers first; ListBloemProviderArtworkJobs) every second. planRun puts these
// jobs in the lane wherever they were launched from, with the provider-lookup admission and no
// permit (bloem_artwork_admission.go). Nor is it background media (backgroundAssetLane): under the
// background CPU budget the launched thumbnails waited behind previews and sprites (16 of them parked in
// BackgroundBudget.wait in a goroutine dump, 2026-12-01).

const (
	bloemProviderArtworkWorkerCount = 8
	bloemProviderArtworkTick        = time.Second
)

type bloemProviderArtworkQueue interface {
	ListBloemProviderArtworkJobs(context.Context, int) ([]storage.Job, error)
}

// startBloemProviderArtwork launches queued provider artwork every tick until ctx ends: at most two
// lanes' worth a tick, and none that is already running or waiting (launch skips active jobs), so a
// blocked lane takes no new work.
func (service *Service) startBloemProviderArtwork(ctx context.Context) {
	queue, ok := service.repository.(bloemProviderArtworkQueue)
	if !ok {
		return
	}
	go func() {
		ticker := time.NewTicker(bloemProviderArtworkTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			jobs, err := queue.ListBloemProviderArtworkJobs(ctx, 2*bloemProviderArtworkWorkerCount)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("provider artwork could not be listed; retried next tick", "error", err)
				}
				continue
			}
			for _, job := range jobs {
				service.launch(job)
			}
		}
	}()
}
