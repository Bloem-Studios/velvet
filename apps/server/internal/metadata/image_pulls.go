package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	imagePullPoll         = 2 * time.Second
	imagePullLease        = 10 * time.Minute
	imagePullTimeout      = 5 * time.Minute
	defaultImagePullHosts = 6
	// Website plugins read pages, not APIs, so their image hosts get fewer
	// simultaneous downloads.
	websiteImagePullHosts = 2
)

// imagePullRetryDelays is the wait before each retry of a pull that
// downloaded nothing; a pull that fails again after the last is dropped
// until the entity's next refresh queues it again.
var imagePullRetryDelays = []time.Duration{5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 8 * time.Hour, 24 * time.Hour}

type imagePullRepository interface {
	EnqueueProviderImagePull(context.Context, storage.ProviderImagePull) error
	ClaimDueProviderImagePulls(context.Context, time.Time, int, time.Duration) ([]storage.ProviderImagePull, error)
	CompleteProviderImagePull(context.Context, string, string, int64) error
	RetryProviderImagePull(context.Context, string, string, int64, time.Time, string) error
}

// imagePuller downloads queued provider image lists with its own workers,
// apart from the job lanes that run provider refreshes.
type imagePuller struct {
	repository imagePullRepository
	workers    chan struct{}
	wake       chan struct{}
	cancel     context.CancelFunc
	done       sync.WaitGroup
}

// StartImagePulls makes background refreshes queue their image downloads and
// starts workers goroutines that download them. Interactive refreshes still
// download while the person waits. It does nothing when the repository cannot
// queue pulls or pulls already started.
//
// The pull queue is a separate coalescing queue, not an OperationalJob. Holding it stays an optional
// repository capability on purpose: without it, background refreshes download
// inline the way interactive ones do, and nothing is skipped.
func (service *Service) StartImagePulls(workers int) {
	repository, ok := service.repository.(imagePullRepository)
	if !ok || service.imagePulls.repository != nil {
		return
	}
	if workers < 1 {
		workers = 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	service.imagePulls = imagePuller{repository: repository, workers: make(chan struct{}, workers),
		wake: make(chan struct{}, 1), cancel: cancel}
	service.imagePulls.done.Add(1)
	go service.pullImages(ctx)
}

// StopImagePulls stops claiming pulls and waits for running downloads to
// stop. A pull cut short is claimed again once its lease runs out.
func (service *Service) StopImagePulls() error {
	if service.imagePulls.cancel == nil {
		return nil
	}
	service.imagePulls.cancel()
	service.imagePulls.done.Wait()
	return nil
}

func (service *Service) queuesImagePull(actor string) bool {
	return service.imagePulls.repository != nil && strings.HasPrefix(actor, "system:")
}

// queueEntityImagePull saves the refresh's image list for the pull workers.
// It reports false when the claims carry no images. A website plugin queues
// every set it returned in a {"sets":[...]} wrapper; continueWalk asks the
// pull to requeue the entity once it finishes, so the walk of the provider's
// galleries resumes. Every other provider queues its one set as before.
func (service *Service) queueEntityImagePull(ctx context.Context, provider storage.MetadataProvider, entityKind,
	entityID string, claims []storage.ProviderMetadataClaim, actor string, continueWalk bool) (bool, error) {
	imageKind, sets, found := entityImageSetsFromClaims(provider, claims)
	if !found {
		return false, nil
	}
	withImages := make([]providerEntityImageSet, 0, len(sets))
	for _, value := range sets {
		if len(value.Images) > 0 {
			withImages = append(withImages, value)
		}
	}
	if len(withImages) == 0 {
		return false, nil
	}
	if string(imageKind) != entityKind {
		return false, ErrInvalidResult
	}
	var encoded []byte
	var err error
	if provider.IsWebsitePlugin() {
		encoded, err = encodeImagePullSets(withImages, continueWalk)
	} else {
		encoded, err = json.Marshal(withImages[0])
	}
	if err != nil {
		return false, err
	}
	if err := service.imagePulls.repository.EnqueueProviderImagePull(ctx, storage.ProviderImagePull{
		ProviderID: provider.ID, EntityID: entityID, EntityKind: entityKind, Actor: actor, ImageSetJSON: encoded}); err != nil {
		return false, err
	}
	select {
	case service.imagePulls.wake <- struct{}{}:
	default:
	}
	return true, nil
}

// imagePullSetsWrapper is a website plugin's queued pull: every set its run
// returned, and whether the pull resumes the walk when it finishes.
type imagePullSetsWrapper struct {
	Sets     []providerEntityImageSet `json:"sets"`
	Continue bool                     `json:"continue,omitempty"`
}

// encodeImagePullSets wraps sets for one queued pull. A pull row holds at
// most storage.MaxProviderImagePullSetBytes, so when the sets do not fit it
// keeps the first sets that do and sets continue, letting the next run
// return the rest.
func encodeImagePullSets(sets []providerEntityImageSet, continueWalk bool) ([]byte, error) {
	for {
		encoded, err := json.Marshal(imagePullSetsWrapper{Sets: sets, Continue: continueWalk})
		if err != nil || len(encoded) <= storage.MaxProviderImagePullSetBytes || len(sets) == 1 {
			return encoded, err
		}
		sets, continueWalk = sets[:len(sets)-1], true
	}
}

// decodeImagePullSets reads a queued pull: a {"sets":[...]} wrapper from a
// website plugin, or the single set every other provider queues.
func decodeImagePullSets(encoded json.RawMessage) ([]providerEntityImageSet, bool, error) {
	var wrapper struct {
		Sets     []providerEntityImageSet `json:"sets"`
		Continue bool                     `json:"continue"`
	}
	if err := json.Unmarshal(encoded, &wrapper); err == nil && wrapper.Sets != nil {
		return wrapper.Sets, wrapper.Continue, nil
	}
	var single providerEntityImageSet
	if err := json.Unmarshal(encoded, &single); err != nil {
		return nil, false, err
	}
	return []providerEntityImageSet{single}, false, nil
}

// metadataInterestRequeuer puts an entity back in the provider's interest
// queue, so a pull that cut a website walk short resumes it.
type metadataInterestRequeuer interface {
	RequeueMetadataInterest(context.Context, string, string, time.Time) error
}

var _ metadataInterestRequeuer = (*storage.Database)(nil)

func (service *Service) pullImages(ctx context.Context) {
	defer service.imagePulls.done.Done()
	var running sync.WaitGroup
	defer running.Wait()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-service.imagePulls.wake:
		}
		free := cap(service.imagePulls.workers) - len(service.imagePulls.workers)
		var pulls []storage.ProviderImagePull
		if free > 0 {
			pulls, _ = service.imagePulls.repository.ClaimDueProviderImagePulls(ctx, time.Now().UTC(), free, imagePullLease)
		}
		for _, pull := range pulls {
			service.imagePulls.workers <- struct{}{}
			running.Add(1)
			go func(pull storage.ProviderImagePull) {
				defer running.Done()
				defer func() { <-service.imagePulls.workers }()
				service.runImagePull(ctx, pull)
				select {
				case service.imagePulls.wake <- struct{}{}:
				default:
				}
			}(pull)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(imagePullPoll)
	}
}

// runImagePull downloads one queued image list, set by set. A set that
// imported nothing for a reason that may pass (a timeout, a 5xx) retries the
// whole pull later; imports are idempotent, so sets already imported are not
// duplicated. Any other failure records a failure event and the pull carries
// on with the remaining sets. A finished pull that continues a website walk
// requeues the entity's interest refresh, but only when it imported a
// gallery Core did not have; a walk that brings nothing new ends.
func (service *Service) runImagePull(ctx context.Context, pull storage.ProviderImagePull) {
	repository := service.imagePulls.repository
	finishContext := context.WithoutCancel(ctx)
	complete := func() {
		_ = repository.CompleteProviderImagePull(finishContext, pull.ProviderID, pull.EntityID, pull.Revision)
		if done := service.scenePullDone.Load(); done != nil && pull.EntityKind == "scene" {
			(*done)(pull.EntityID)
		}
	}
	provider, err := service.repository.GetMetadataProvider(ctx, pull.ProviderID)
	if err != nil {
		if errors.Is(err, storage.ErrMetadataProviderNotFound) {
			complete()
		}
		return
	}
	if !provider.Enabled || !provider.OutboundEnabled || !provider.AutoGalleryPull || !service.imageImportsEnabled {
		complete()
		return
	}
	sets, continueWalk, err := decodeImagePullSets(pull.ImageSetJSON)
	if err != nil {
		complete()
		return
	}
	runID := fmt.Sprintf("image-pull/%s/%s/%d/%d", pull.ProviderID, pull.EntityID, pull.Revision, pull.Attempts)
	runContext := context.WithValue(ctx, metadataRunIDContextKey{}, runID)
	failures := []string{}
	lookup, canLookUp := service.repository.(providerGalleryLookup)
	progressed := false
	for index, value := range sets {
		// The walk resumes only when a gallery Core did not have came in.
		known := false
		if continueWalk && canLookUp && value.GalleryExternalID != "" {
			// A failed lookup counts as known, so it never extends the walk.
			exists, lookupErr := lookup.ProviderGalleryExists(runContext, provider.ID, value.GalleryExternalID)
			known = lookupErr != nil || exists
		}
		pullContext, cancel := context.WithTimeout(runContext, imagePullTimeout)
		imported, importErr := service.importEntityImageSet(pullContext, provider, pull.EntityKind, pull.EntityID,
			storage.CatalogEntityKind(pull.EntityKind), value, pull.Actor)
		cancel()
		if ctx.Err() != nil {
			// Shutting down: leave the pull claimed so it runs again after its lease.
			return
		}
		if importErr == nil || imported > 0 {
			progressed = progressed || !known
			continue
		}
		reason := galleryImportFailureReason(importErr)
		if retryableImagePull(importErr) && pull.Attempts < len(imagePullRetryDelays) {
			_ = repository.RetryProviderImagePull(finishContext, pull.ProviderID, pull.EntityID, pull.Revision,
				time.Now().Add(imagePullRetryDelays[pull.Attempts]), reason)
			return
		}
		phase := "gallery-import-failed"
		if index > 0 {
			phase = fmt.Sprintf("gallery-import-failed/%d", index)
		}
		failures = append(failures, phase, reason)
	}
	complete()
	for index := 0; index < len(failures); index += 2 {
		_ = service.repository.RecordMetadataProviderEvent(finishContext, storage.MetadataProviderEvent{
			ID:         metadataEventID(runContext, failures[index]),
			ProviderID: provider.ID, LibraryID: provider.LibraryID, Action: storage.MetadataProviderGalleryImportFailed,
			Actor: pull.Actor, EntityID: pull.EntityID,
			DetailJSON: safeEventDetail(map[string]any{"reason": failures[index+1], "attempts": pull.Attempts + 1}),
			OccurredAt: time.Now().UTC(),
		})
	}
	if continueWalk && progressed {
		service.requeueInterest(finishContext, provider, pull.EntityID, time.Now().UTC())
	}
}

// retryableImagePull reports whether a pull that imported nothing may
// succeed later. A partial download keeps the images it got and is not
// retried; the next refresh queues the list again.
func retryableImagePull(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrProviderFailed)
}

// acquireImageHost waits for one of limit download slots on host, shared by
// every refresh and pull, and returns the function that frees it. The first
// caller for a host fixes how many slots it has.
func (service *Service) acquireImageHost(ctx context.Context, host string, limit int) (func(), error) {
	host = strings.ToLower(strings.TrimSpace(host))
	service.hostSlotsMu.Lock()
	if service.hostSlots == nil {
		service.hostSlots = map[string]chan struct{}{}
	}
	slots, ok := service.hostSlots[host]
	if !ok {
		slots = make(chan struct{}, limit)
		service.hostSlots[host] = slots
	}
	service.hostSlotsMu.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetScenePullDone sets done to be told each scene whose image pull completed
// or was removed, after its retries too: the scene's
// frame-cover gate may be released, so the presentation walk can look again.
func (service *Service) SetScenePullDone(done func(sceneID string)) {
	service.scenePullDone.Store(&done)
}
