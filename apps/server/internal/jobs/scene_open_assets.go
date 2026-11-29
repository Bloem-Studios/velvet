package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Scene-open generation. When a person starts watching a scene,
// the rendition being played gets what makes it watchable: its preview, its
// scrubber frames (sprite) and their timing (seek manifest). A scene cover is
// not scene-open work: a frame-grab cover is a last resort for
// when the metadata agents have none, which the background presentation walk
// asks for. What is missing is created, what is queued behind
// the background backlog is promoted to the front. Ready previews, including
// stereo previews, can be replaced when the sampling window changes. An open
// requests no first stereo preview, fingerprint, seek video, or heatmap.
//
// The jobs run in their own small lane (laneSceneOpenAsset), ahead of the
// background backlog. They wait for resource admission (memory, I/O and CPU
// pressure) like background work, but not for the background pause, as the
// on-open nominal frame rate probe does; they take no processing permit, so
// the lane's workers bound them instead. Per-device stall breakers, source
// holds and shutdown still apply: hardware planning is the same for every
// lane, a source that is offline queues nothing (the request needs an
// available copy) and a source hold (source_disabled, no_readable_copy) is
// never retried here, the source wait sweep owns it.
//
// Bounds: a rendition is checked once per sceneOpenAssetRecheck; one
// account's opens hold at most SceneOpenAssetsPerAccount jobs and the server
// at most SceneOpenAssetsInFlight (counted in storage, so it holds across
// restarts); a failed asset is retried at most once per sceneOpenAssetRetry
// and never past the walk's attempt limit, or when its failure says the file
// itself is broken. A person's explicit request always outranks a scene open.
const (
	// SceneOpenAssetsInFlight bounds the scene-open jobs queued or running on
	// the server; SceneOpenAssetsPerAccount those one account's opens hold.
	SceneOpenAssetsInFlight   = 16
	SceneOpenAssetsPerAccount = 8
	// sceneOpenAssetWorkers is how many scene-open jobs run at once.
	sceneOpenAssetWorkers = 2
	// sceneOpenAssetRecheck is how long a rendition that was checked is not
	// checked again, so repeated opens of one scene cost one read.
	sceneOpenAssetRecheck = 10 * time.Minute
	// sceneOpenAssetRetry is how long a failed asset a scene open retried is
	// not retried again by a scene open.
	sceneOpenAssetRetry = time.Hour
	// sceneOpenAssetRemembered bounds the remembered renditions and retries.
	sceneOpenAssetRemembered = 10_000
	// sceneOpenAssetQueue bounds the opens waiting to be checked, and
	// sceneOpenAssetTimeout one check.
	sceneOpenAssetQueue   = 32
	sceneOpenAssetTimeout = 15 * time.Second
)

// SceneOpenAssetRequest names the rendition a person started playing.
type SceneOpenAssetRequest struct {
	LibraryID, SceneID, RenditionID, BlobID string
}

// SceneOpenAssetResult says what one open did.
type SceneOpenAssetResult struct {
	// Queued counts the jobs it created or promoted to the front, Retried the
	// failed assets it queued again (counted in Queued too).
	Queued, Retried int
	// Skipped says why it stopped early or did nothing: "recent",
	// "unavailable", "account_full", "queue_full", "unsupported" or "".
	Skipped string
}

// sceneOpenAssetStore is what scene-open generation needs of the repository
// beyond the walk's requests.
type sceneOpenAssetStore interface {
	CountActiveSceneOpenAssetJobs(context.Context, int) (int, error)
	CountActiveSceneOpenAssetJobsForAccount(context.Context, string, int) (int, error)
	RegenerateSceneOpenAsset(context.Context, string, string, string, string) (storage.GeneratedAsset, storage.Job, bool, error)
}

type previewReplacementStore interface {
	PreviewReplacementSource(context.Context, string, string) (storage.PreviewReplacementSource, error)
	RegeneratePreviewReplacement(context.Context, string, string, string, storage.SeekAssetParameters) (storage.GeneratedAsset, storage.Job, bool, error)
}

// sceneOpenAssets is scene-open generation's state: renditions checked
// recently, failed assets retried recently, and the queue of opens to check.
// The bounds on jobs in flight are counted in storage, where
// each scene-open job names its account, so they hold across restarts.
type sceneOpenAssets struct {
	mutex   sync.Mutex
	now     func() time.Time
	checked map[string]time.Time
	retried map[string]time.Time
	// limit overrides SceneOpenAssetsInFlight (tests).
	limit int
	// requesting serializes the in-flight count and the requests it allows.
	requesting sync.Mutex
	queue      chan sceneOpenAssetWork
}

type sceneOpenAssetWork struct {
	account string
	request SceneOpenAssetRequest
}

func (state *sceneOpenAssets) clock() time.Time {
	if state.now != nil {
		return state.now()
	}
	return time.Now()
}

func (state *sceneOpenAssets) inFlightLimit() int {
	if state.limit > 0 {
		return state.limit
	}
	return SceneOpenAssetsInFlight
}

// remember records key at now in times unless it was recorded within window,
// and reports whether it did. Past sceneOpenAssetRemembered entries it forgets
// the expired ones, and refuses when none has expired. The caller holds mutex.
func remember(times map[string]time.Time, key string, now time.Time, window time.Duration) bool {
	if at, ok := times[key]; ok && now.Sub(at) < window {
		return false
	}
	if len(times) >= sceneOpenAssetRemembered {
		for each, at := range times {
			if now.Sub(at) >= window {
				delete(times, each)
			}
		}
		if len(times) >= sceneOpenAssetRemembered {
			return false
		}
	}
	times[key] = now
	return true
}

// claimRendition reports whether renditionID was not checked within
// sceneOpenAssetRecheck and, if so, remembers it as checked.
func (state *sceneOpenAssets) claimRendition(renditionID string) bool {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if state.checked == nil {
		state.checked = make(map[string]time.Time)
	}
	return remember(state.checked, renditionID, state.clock(), sceneOpenAssetRecheck)
}

// forgetRendition lets a rendition be checked again at its next open, after
// a check a limit or a failure cut short.
func (state *sceneOpenAssets) forgetRendition(renditionID string) {
	state.mutex.Lock()
	delete(state.checked, renditionID)
	state.mutex.Unlock()
}

// claimRetry reports whether failed asset assetID may be retried now, at
// most once per sceneOpenAssetRetry, and if so remembers the retry.
func (state *sceneOpenAssets) claimRetry(assetID string) bool {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if state.retried == nil {
		state.retried = make(map[string]time.Time)
	}
	return remember(state.retried, assetID, state.clock(), sceneOpenAssetRetry)
}

// RequestSceneOpenAssets asks, without blocking, for the presentation assets
// of the rendition a person just started playing (see the top of this file).
// account identifies the person (a digest). It reports whether the open was
// accepted; a full queue drops it, and the next open asks again.
func (service *Service) RequestSceneOpenAssets(account string, request SceneOpenAssetRequest) bool {
	if request.RenditionID == "" || request.BlobID == "" || request.LibraryID == "" {
		return false
	}
	service.mutex.Lock()
	queue := service.sceneOpenAssets.queue
	service.mutex.Unlock()
	if queue == nil {
		return false
	}
	select {
	case queue <- sceneOpenAssetWork{account: account, request: request}:
		return true
	default:
		return false
	}
}

// startSceneOpenAssets starts checking accepted opens with the recovery
// context.
func (service *Service) startSceneOpenAssets(ctx context.Context) {
	service.mutex.Lock()
	if service.sceneOpenAssets.queue != nil {
		service.mutex.Unlock()
		return
	}
	queue := make(chan sceneOpenAssetWork, sceneOpenAssetQueue)
	service.sceneOpenAssets.queue = queue
	service.mutex.Unlock()
	service.waiters.Add(1)
	go func() {
		defer service.waiters.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case work := <-queue:
				checkCtx, cancel := context.WithTimeout(ctx, sceneOpenAssetTimeout)
				if _, err := service.QueueSceneOpenAssets(checkCtx, work.account, work.request); err != nil &&
					checkCtx.Err() == nil {
					slog.Warn("scene open generation could not be queued", "rendition_id", work.request.RenditionID,
						"error", err)
				}
				cancel()
			}
		}
	}()
}

// sceneOpenAdmission is one bounded admission of scene-open jobs, under
// sceneOpenAssets.requesting: the server's and the account's active
// scene-open jobs, read from storage when it began and counted up as it
// creates more.
type sceneOpenAdmission struct {
	service             *Service
	store               sceneOpenAssetStore
	account             string
	active, accountJobs int
	queued, retried     int
	skipped             string
}

// admitSceneOpen begins a bounded admission for account. The caller holds
// sceneOpenAssets.requesting.
func (service *Service) admitSceneOpen(ctx context.Context, store sceneOpenAssetStore,
	account string) (*sceneOpenAdmission, error) {
	state := &service.sceneOpenAssets
	active, err := store.CountActiveSceneOpenAssetJobs(ctx, state.inFlightLimit())
	if err != nil {
		return nil, err
	}
	accountJobs, err := store.CountActiveSceneOpenAssetJobsForAccount(ctx, account, SceneOpenAssetsPerAccount)
	if err != nil {
		return nil, err
	}
	return &sceneOpenAdmission{service: service, store: store, account: account, active: active,
		accountJobs: accountJobs}, nil
}

// room reports why one more job may not be created, or "".
func (admission *sceneOpenAdmission) room() string {
	switch {
	case admission.active >= admission.service.sceneOpenAssets.inFlightLimit():
		return "queue_full"
	case admission.accountJobs >= SceneOpenAssetsPerAccount:
		return "account_full"
	}
	return ""
}

// counted records a job this admission created.
func (admission *sceneOpenAdmission) counted() {
	admission.active++
	admission.accountJobs++
	admission.queued++
}

// take runs one request through the jobs service's admission (which
// launches what it creates); a failed asset it finds is retried once under
// the rules at the top of this file. A full bound sets skipped and creates
// nothing.
func (admission *sceneOpenAdmission) take(ctx context.Context,
	request func() (storage.GeneratedAsset, storage.Job, bool, error), retry retrySceneOpenAsset) error {
	if stopped := admission.room(); stopped != "" {
		admission.skipped = stopped
		return nil
	}
	if retry == nil {
		retry = func(asset storage.GeneratedAsset) (storage.GeneratedAsset, storage.Job, bool, error) {
			return admission.store.RegenerateSceneOpenAsset(ctx, asset.LibraryID, asset.ID,
				sceneOpenRetryKey(asset), admission.account)
		}
	}
	queued, retried, err := admission.service.requestAndRetrySceneOpenAsset(request, retry)
	if queued {
		admission.counted()
	}
	if retried {
		admission.retried++
	}
	return err
}

type retrySceneOpenAsset func(storage.GeneratedAsset) (storage.GeneratedAsset, storage.Job, bool, error)

func (service *Service) requestAndRetrySceneOpenAsset(
	request func() (storage.GeneratedAsset, storage.Job, bool, error), retry retrySceneOpenAsset,
) (bool, bool, error) {
	var retried bool
	_, queued, err := service.admit(func() (storage.Job, bool, error) {
		asset, job, created, err := request()
		state := &service.sceneOpenAssets
		if err != nil || created || !sceneOpenRetries(asset) || !state.claimRetry(asset.ID) {
			return job, created, err
		}
		_, retryJob, created, err := retry(asset)
		if errors.Is(err, storage.ErrPreviewRefreshDeferred) {
			// No attempt was made, so the next request can check capacity again.
			state.mutex.Lock()
			delete(state.retried, asset.ID)
			state.mutex.Unlock()
		}
		if err != nil {
			return storage.Job{}, false, fmt.Errorf("retry generated asset %s: %w", asset.ID, err)
		}
		if created {
			retried = true
			return retryJob, true, nil
		}
		return job, false, nil
	})
	return queued, retried, err
}

func previewReplacementRetry(ctx context.Context, store previewReplacementStore, params storage.SeekAssetParameters) retrySceneOpenAsset {
	return func(asset storage.GeneratedAsset) (storage.GeneratedAsset, storage.Job, bool, error) {
		return store.RegeneratePreviewReplacement(ctx, asset.LibraryID, asset.ID, sceneOpenRetryKey(asset), params)
	}
}

// sceneOpenRetryKey names one failure of asset (its attempts and when it was
// recorded): opens of one failure share one retry, a later failure gets its
// own.
func sceneOpenRetryKey(asset storage.GeneratedAsset) string {
	return fmt.Sprintf("scene-open-retry-%s-%d-%d", asset.ID, asset.AttemptCount, asset.UpdatedAt.UnixNano())
}

// QueueSceneOpenAssets checks the played rendition and queues or promotes
// what it is missing, within the bounds at the top of this file.
func (service *Service) QueueSceneOpenAssets(ctx context.Context, account string,
	request SceneOpenAssetRequest) (SceneOpenAssetResult, error) {
	store, ok := service.repository.(sceneOpenAssetStore)
	if !ok || service.generatedAssets == nil || request.RenditionID == "" || request.BlobID == "" {
		return SceneOpenAssetResult{Skipped: "unsupported"}, nil
	}
	state := &service.sceneOpenAssets
	if !state.claimRendition(request.RenditionID) {
		return SceneOpenAssetResult{Skipped: "recent"}, nil
	}
	targets, _, err := service.repository.ListPresentationAssetTargetPage(ctx, storage.PresentationAssetTargetPage{
		BlobIDs: []string{request.BlobID}, Limit: presentationPageTargets, MaxTargets: presentationPageTargets,
		IncludeCovered: true})
	if err != nil {
		state.forgetRendition(request.RenditionID)
		return SceneOpenAssetResult{}, fmt.Errorf("read the played rendition: %w", err)
	}
	var target *storage.PresentationAssetRepairTarget
	for index := range targets {
		if targets[index].RenditionID == request.RenditionID && targets[index].LibraryID == request.LibraryID {
			target = &targets[index]
		}
	}
	if target == nil {
		// Too short, without video, or no available copy on an enabled
		// source: nothing to queue until the next recheck.
		return SceneOpenAssetResult{Skipped: "unavailable"}, nil
	}
	state.requesting.Lock()
	defer state.requesting.Unlock()
	admission, err := service.admitSceneOpen(ctx, store, account)
	if err != nil {
		state.forgetRendition(request.RenditionID)
		return SceneOpenAssetResult{}, err
	}
	previewDeferred := false
	stop := func(err error) (SceneOpenAssetResult, error) {
		if err != nil || admission.skipped != "" || previewDeferred {
			// Cut short: the rendition is checked again at its next open.
			state.forgetRendition(request.RenditionID)
		}
		return SceneOpenAssetResult{Queued: admission.queued, Retried: admission.retried, Skipped: admission.skipped}, err
	}

	requests := sceneOpenSeekRequests(*target)
	if target.NeedsStereoPreviewRefresh && service.stereoPreviews.Backlog > 0 {
		params := automaticPreviewRequest(storage.SeekAssetStereoPreview, target.RenditionID, target.DurationMS, service.stereoPreviews)
		params.parameters.SceneOpen = true
		params.parameters.PreviewRefresh = true
		requests = append(requests, params)
	}
	for _, params := range requests {
		err := admission.takeSeek(ctx, target.LibraryID, target.BlobID, params)
		if errors.Is(err, storage.ErrPreviewRefreshDeferred) {
			previewDeferred = true
			continue
		}
		if params.parameters.Kind == storage.SeekAssetStereoPreview && errors.Is(err, storage.ErrStereoPreviewUnavailable) {
			continue
		}
		if err != nil || admission.skipped != "" {
			return stop(err)
		}
	}
	return stop(nil)
}

// QueueViewedPreview is best effort for authorized content reads. The browser
// keeps receiving the old file even when no slot is available.
func (service *Service) QueueViewedPreview(ctx context.Context, libraryID, assetID string) error {
	previews, supported := service.repository.(previewReplacementStore)
	if !supported || service.generatedAssets == nil || !service.viewedPreviewRequesting.TryLock() {
		return nil
	}
	defer service.viewedPreviewRequesting.Unlock()
	source, err := previews.PreviewReplacementSource(ctx, libraryID, assetID)
	if err != nil || source.RenditionID == "" {
		return err
	}
	if source.Kind == storage.SeekAssetStereoPreview && service.stereoPreviews.Backlog < 1 {
		return nil
	}
	request := automaticPreviewRequest(source.Kind, source.RenditionID, source.DurationMS, service.stereoPreviews)
	request.parameters.PreviewRefresh = true
	request.parameters.PreviewOnView = true
	_, _, err = service.requestAndRetrySceneOpenAsset(func() (storage.GeneratedAsset, storage.Job, bool, error) {
		return service.repository.RequestSeekAsset(ctx, libraryID, source.BlobID, request.key, request.parameters)
	}, previewReplacementRetry(ctx, previews, request.parameters))
	if errors.Is(err, storage.ErrPreviewRefreshDeferred) || errors.Is(err, storage.ErrStereoPreviewUnavailable) ||
		errors.Is(err, storage.ErrGeneratedAssetNotFound) {
		return nil
	}
	return err
}

func (admission *sceneOpenAdmission) takeSeek(ctx context.Context, libraryID, blobID string,
	request sceneOpenSeekRequest) error {
	request.parameters.SceneOpenAccount = admission.account
	var retry retrySceneOpenAsset
	if request.parameters.PreviewRefresh {
		if store, ok := admission.service.repository.(previewReplacementStore); ok {
			retry = previewReplacementRetry(ctx, store, request.parameters)
		}
	}
	return admission.take(ctx, func() (storage.GeneratedAsset, storage.Job, bool, error) {
		return admission.service.repository.RequestSeekAsset(ctx, libraryID, blobID, request.key, request.parameters)
	}, retry)
}

// queueSceneOpenManifest requests, through the same bounded admission, the
// seek manifest of a sprite a scene open asked for: at
// the sprite's scene-open priority and on its account, which the finished
// sprite no longer holds. An existing failed or stale manifest is retried
// under the scene-open rules, never repaired at background priority. Past a
// bound it is left to the walk, or the next open.
func (service *Service) queueSceneOpenManifest(ctx context.Context, sprite storage.GeneratedAsset,
	renditionID, spriteRequest string) error {
	store, ok := service.repository.(sceneOpenAssetStore)
	if !ok {
		return nil
	}
	state := &service.sceneOpenAssets
	state.requesting.Lock()
	defer state.requesting.Unlock()
	admission, err := service.admitSceneOpen(ctx, store, storage.JobRequestSceneOpenAccount(spriteRequest))
	if err != nil {
		return err
	}
	return admission.take(ctx, func() (storage.GeneratedAsset, storage.Job, bool, error) {
		return service.requestSeekManifest(ctx, sprite.LibraryID, sprite.BlobID, renditionID, sprite.ID, spriteRequest)
	}, nil)
}

// sceneOpenSeekRequest is one seek asset request of the walk.
type sceneOpenSeekRequest struct {
	key        string
	parameters storage.SeekAssetParameters
}

func automaticPreviewRequest(kind storage.SeekAssetKind, renditionID string, durationMS int64,
	stereo StereoPreviewSettings) sceneOpenSeekRequest {
	params := storage.SeekAssetParameters{Kind: kind, RenditionID: renditionID,
		Width: 320, Height: 180, DurationMS: min(int64(10_000), durationMS)}
	key := "presentation-preview-"
	if kind == storage.SeekAssetStereoPreview {
		key = "presentation-stereo-preview-"
		params.Width, params.Height, params.CropDegrees = stereo.EyeSize, stereo.EyeSize, stereo.CropDegrees
	}
	return sceneOpenSeekRequest{key: key + renditionID, parameters: params}
}

// sceneOpenSeekRequests are the walk's preview, sprite and (once the sprite
// is ready) seek manifest requests of target, at scene-open priority. They
// match schedulePresentationTargets field for field, so they name the same
// assets.
func sceneOpenSeekRequests(target storage.PresentationAssetRepairTarget) []sceneOpenSeekRequest {
	interval := max(int64(10_000), (target.DurationMS+399)/400)
	frameCount := (target.DurationMS + interval - 1) / interval
	columns := min(int64(20), frameCount)
	rows := (frameCount + columns - 1) / columns
	var requests []sceneOpenSeekRequest
	if !target.HasPreview || target.NeedsPreviewRefresh {
		preview := automaticPreviewRequest(storage.SeekAssetPreview, target.RenditionID, target.DurationMS, StereoPreviewSettings{})
		preview.parameters.SceneOpen = true
		preview.parameters.PreviewRefresh = target.NeedsPreviewRefresh
		requests = append(requests, preview)
	}
	requests = append(requests, sceneOpenSeekRequest{"presentation-sprite-" + target.RenditionID,
		storage.SeekAssetParameters{Kind: storage.SeekAssetSprite, RenditionID: target.RenditionID,
			Width: 160, Height: 90, IntervalMS: interval, Columns: columns, Rows: rows, SceneOpen: true}})
	if target.ReadySpriteAssetID != "" {
		requests = append(requests, sceneOpenSeekRequest{"presentation-vtt-" + target.RenditionID,
			storage.SeekAssetParameters{Kind: storage.SeekAssetVTT, RenditionID: target.RenditionID,
				SpriteAssetID: target.ReadySpriteAssetID, SceneOpen: true}})
	}
	return requests
}

// sceneOpenRetries reports whether a scene open may queue a failed or stale
// asset again: never a source hold (the source wait sweep owns it), never
// one whose failure says the file itself is broken, and never past the
// walk's automatic attempt limit, so a broken file cannot loop.
func sceneOpenRetries(asset storage.GeneratedAsset) bool {
	switch asset.Status {
	case string(storage.GeneratedAssetStale):
		return true
	case string(storage.GeneratedAssetFailed):
	default:
		return false
	}
	switch asset.Error.Code {
	case "source_disabled", "no_readable_copy", "media_damaged", "media_undecodable":
		return false
	}
	return asset.AttemptCount < storage.AutomaticPresentationAssetAttemptLimit
}

// queuePersonManifest requests the seek manifest of a sprite a person asked
// for at a person's priority. An existing failed or stale
// manifest is regenerated at that priority, once per failure and never past
// the rules sceneOpenRetries keeps, so a broken file cannot loop.
func (service *Service) queuePersonManifest(ctx context.Context, sprite storage.GeneratedAsset,
	renditionID, spriteRequest string) error {
	var manifest storage.GeneratedAsset
	_, created, err := service.admit(func() (storage.Job, bool, error) {
		var job storage.Job
		var created bool
		var err error
		manifest, job, created, err = service.requestSeekManifest(ctx, sprite.LibraryID, sprite.BlobID, renditionID,
			sprite.ID, spriteRequest)
		return job, created, err
	})
	if err != nil || created || !sceneOpenRetries(manifest) {
		return err
	}
	_, _, err = service.admit(func() (storage.Job, bool, error) {
		_, job, created, err := service.repository.RegenerateThumbnail(ctx, manifest.LibraryID, manifest.ID,
			"person-manifest-"+sceneOpenRetryKey(manifest), true)
		return job, created, err
	})
	return err
}
