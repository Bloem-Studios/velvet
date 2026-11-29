package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Preview generation policy (storage.PreviewGenerationPolicy).
// Hover previews and scrubbers are made on demand: the queued jobs a viewer's
// scene cards or an opened scene marked start as soon as their
// lane has room, and may decode on a GPU. Every other background job of those
// asset types is backlog, which the policy runs in full (background), at a
// trickle of a few starts an hour per asset type in software (trickle), or
// not at all (on_demand_only).
//
// The policy holds backlog jobs in two places, and in neither does a held job
// leave the queue or lose its age:
//
//   - launchRunnable lists a lane's backlog without the held asset types, so
//     held jobs never fill the listing ahead of the lane's other work (the
//     background lane also runs covers, thumbnails and captions);
//   - run checks every backlog job of those types before it takes a worker,
//     whichever path launched it, and a held one returns unclaimed, queued.
//
// The safety-net pass (recoveryInterval) offers the backlog again, so a
// trickle start that comes due, or a policy change, takes effect within a
// few seconds. Marked jobs pass both checks; the lane's workers, the
// processing permits, resource admission and the per-device breakers bound
// them as before. Nothing here touches perceptual fingerprints, covers or a
// person's playback (scene-open) or explicit requests, which run in lanes the
// policy never sees.

// previewTrickle spaces each asset type's backlog starts under the trickle:
// at most perHour an hour, one every hour/perHour. It is in memory, so a
// restart allows one start of each type at once.
type previewTrickle struct {
	mutex sync.Mutex
	last  map[storage.SeekAssetKind]time.Time
	// now overrides time.Now (tests).
	now func() time.Time
}

func (trickle *previewTrickle) clock() time.Time {
	if trickle.now != nil {
		return trickle.now()
	}
	return time.Now()
}

func previewTrickleSpacing(perHour int) time.Duration {
	return time.Hour / time.Duration(max(1, perHour))
}

// due reports whether kind may start a backlog job now.
func (trickle *previewTrickle) due(kind storage.SeekAssetKind, perHour int) bool {
	trickle.mutex.Lock()
	defer trickle.mutex.Unlock()
	last, started := trickle.last[kind]
	return !started || trickle.clock().Sub(last) >= previewTrickleSpacing(perHour)
}

// take records a backlog start of kind and reports true when one was due.
func (trickle *previewTrickle) take(kind storage.SeekAssetKind, perHour int) bool {
	trickle.mutex.Lock()
	defer trickle.mutex.Unlock()
	now := trickle.clock()
	if last, started := trickle.last[kind]; started && now.Sub(last) < previewTrickleSpacing(perHour) {
		return false
	}
	if trickle.last == nil {
		trickle.last = make(map[storage.SeekAssetKind]time.Time)
	}
	trickle.last[kind] = now
	return true
}

// previewGenerationPolicy is the stored policy. A repository that keeps no
// processing policy runs the backlog as before the policy existed; a policy
// that cannot be read is the default (trickle), the cautious choice.
func (service *Service) previewGenerationPolicy(ctx context.Context) storage.PreviewGenerationPolicy {
	store, ok := service.repository.(processing.Store)
	if !ok {
		return storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground}
	}
	policy, err := store.GetProcessingPolicy(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("preview generation policy could not be read; the backlog trickles", "error", err)
		}
		return storage.DefaultPreviewGeneration()
	}
	return policy.PreviewGenerationPolicy()
}

// previewLaneKinds are the governed asset types each background lane runs.
func previewLaneKinds(lane workerLane) []storage.SeekAssetKind {
	switch lane {
	case laneSprite:
		return []storage.SeekAssetKind{storage.SeekAssetSprite}
	case laneStereoPreview:
		return []storage.SeekAssetKind{storage.SeekAssetStereoPreview}
	case laneGeneratedAsset:
		// Previews, and the preview refreshes of either kind that run here.
		return []storage.SeekAssetKind{storage.SeekAssetPreview, storage.SeekAssetStereoPreview}
	default:
		return nil
	}
}

// heldPreviewKinds are the governed asset types whose backlog lane may not
// start now under policy.
func (service *Service) heldPreviewKinds(policy storage.PreviewGenerationPolicy, lane workerLane) []storage.SeekAssetKind {
	var held []storage.SeekAssetKind
	for _, kind := range previewLaneKinds(lane) {
		switch policy.Mode {
		case storage.PreviewGenerationOnDemandOnly:
			held = append(held, kind)
		case storage.PreviewGenerationTrickle:
			if !service.previewTrickle.due(kind, policy.TricklePerHour) {
				held = append(held, kind)
			}
		}
	}
	return held
}

type heldAssetQueue interface {
	ListRunnableGeneratedAssetJobsHolding(context.Context, storage.GeneratedAssetJobLane, int, bool,
		[]storage.SeekAssetKind) ([]storage.Job, error)
}

// listBacklogLane lists a lane's runnable backlog without the asset types the
// policy holds for now.
func (service *Service) listBacklogLane(ctx context.Context, policy storage.PreviewGenerationPolicy,
	lane storage.GeneratedAssetJobLane, worker workerLane, limit int, skipHeavy bool) ([]storage.Job, error) {
	held := service.heldPreviewKinds(policy, worker)
	if queue, ok := service.repository.(heldAssetQueue); ok && len(held) > 0 {
		return queue.ListRunnableGeneratedAssetJobsHolding(ctx, lane, limit, skipHeavy, held)
	}
	return service.listAssetLane(ctx, lane, limit, skipHeavy)
}

type viewPriorityReader interface {
	GeneratedAssetJobViewPriority(context.Context, string) (storage.GeneratedAssetJobPriority, error)
}

// previewDecision is what the policy allows a job about to take a worker.
type previewDecision struct {
	// hold keeps the job queued, unclaimed, for a later pass.
	hold bool
	// softwareOnly keeps the job off the GPU: a trickle start without
	// backgroundGPU, or a marked job whose file is kept off the GPU.
	softwareOnly bool
}

// governedPreviewKind is the governed asset type of a background job of
// lane, or "" for any other job. A background-lane job whose asset cannot be
// read (unknown) is governed as an unmarked hover preview: it may be one,
// and holding a cover or caption for a pass, or decoding it in software, is
// cheap where letting an unmarked preview onto a GPU is not. An asset that
// no longer exists decodes nothing, so its job is not governed and its run
// retires it.
func (service *Service) governedPreviewKind(ctx context.Context, job storage.Job, lane workerLane) (
	kind storage.SeekAssetKind, unknown bool) {
	if !isBackgroundAssetJob(job, lane) {
		return "", false
	}
	switch lane {
	case laneSprite:
		return storage.SeekAssetSprite, false
	case laneStereoPreview:
		return storage.SeekAssetStereoPreview, false
	case laneGeneratedAsset:
		var request struct {
			AssetID string `json:"assetId"`
		}
		if json.Unmarshal(job.RequestJSON, &request) != nil || request.AssetID == "" {
			return "", false
		}
		// A preview, or a preview refresh (which runs here whatever its type).
		asset, err := service.repository.GetGeneratedAsset(ctx, job.LibraryID, request.AssetID)
		if errors.Is(err, storage.ErrGeneratedAssetNotFound) {
			return "", false
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("generated asset could not be read; the job follows the preview generation policy",
					"error", err)
			}
			return storage.SeekAssetPreview, true
		}
		if !storage.PreviewGenerationAssetType(asset.Type) {
			return "", false
		}
		return storage.SeekAssetKind(asset.Type), false
	default:
		return "", false
	}
}

// admitPreviewGeneration applies the policy to a job about to take a worker
// of lane. Only background jobs of the governed asset types that no viewer
// asked for are held or kept off the GPU.
func (service *Service) admitPreviewGeneration(ctx context.Context, job storage.Job, lane workerLane) previewDecision {
	kind, unknown := service.governedPreviewKind(ctx, job, lane)
	if kind == "" {
		return previewDecision{}
	}
	policy := service.previewGenerationPolicy(ctx)
	if unknown {
		// The asset read failed: the job is unmarked backlog under the mode,
		// in software only, and a held one reads its asset again next pass.
		switch {
		case policy.Mode == storage.PreviewGenerationBackground:
			return previewDecision{softwareOnly: true}
		case policy.Mode == storage.PreviewGenerationTrickle && service.previewTrickle.take(kind, policy.TricklePerHour):
			return previewDecision{softwareOnly: true}
		}
		service.notePreviewHeld(kind, policy.Mode)
		return previewDecision{hold: true}
	}
	if policy.Mode == storage.PreviewGenerationBackground {
		return previewDecision{}
	}
	if reader, ok := service.repository.(viewPriorityReader); ok {
		priority, err := reader.GeneratedAssetJobViewPriority(ctx, job.ID)
		if err == nil && priority.Marked {
			// On demand: as soon as the lane has room, on any device the
			// file may use (none when it is kept off the GPU).
			return previewDecision{softwareOnly: priority.GPUExcluded}
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("view priority could not be read; the job follows the preview generation policy",
				"asset_type", string(kind), "error", err)
		}
	}
	if policy.Mode == storage.PreviewGenerationOnDemandOnly || !service.previewTrickle.take(kind, policy.TricklePerHour) {
		service.notePreviewHeld(kind, policy.Mode)
		return previewDecision{hold: true}
	}
	slog.Debug("preview generation backlog trickle start", "asset_type", string(kind),
		"per_hour", policy.TricklePerHour, "gpu", policy.BackgroundGPU)
	return previewDecision{softwareOnly: !policy.BackgroundGPU}
}

// previewHeldLogInterval bounds how often held backlog jobs are logged.
const previewHeldLogInterval = 10 * time.Minute

// notePreviewHeld logs, at most once a previewHeldLogInterval, that the
// policy held backlog jobs, with how many since the last log.
func (service *Service) notePreviewHeld(kind storage.SeekAssetKind, mode storage.PreviewGenerationMode) {
	service.mutex.Lock()
	service.previewHeldLog.held++
	now := time.Now()
	if now.Sub(service.previewHeldLog.last) < previewHeldLogInterval {
		service.mutex.Unlock()
		return
	}
	held := service.previewHeldLog.held
	service.previewHeldLog.last, service.previewHeldLog.held = now, 0
	service.mutex.Unlock()
	slog.Info("preview generation policy held backlog jobs", "mode", string(mode), "asset_type", string(kind),
		"held_since_last_log", held)
}
