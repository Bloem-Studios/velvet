package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Seek videos (storage.SeekAssetVideo) are generated in their own lane,
// laneSeekVideo, a few at a time, behind background admission like every
// other background asset and never ahead of playback. The walk below
// requests them for VR renditions; a flat rendition gets one only on demand
// (RequestSeekVideo), when a VR player opens it.
const (
	// DefaultSeekVideoWorkers is how many seek videos render at once.
	DefaultSeekVideoWorkers = 1
	// MaxSeekVideoWorkers bounds SetSeekVideoWorkers.
	MaxSeekVideoWorkers = 4
	// seekVideoWindow is how many renditions one walk pass examines, and
	// seekVideoPageTargets how many seek videos it requests at most.
	seekVideoWindow      = 1000
	seekVideoPageTargets = 8
)

// ErrSeekVideoUnavailable reports that this server cannot generate seek videos.
var ErrSeekVideoUnavailable = errors.New("seek video generation is unavailable")

type seekVideoTargetLister interface {
	ListSeekVideoTargetPage(context.Context, storage.SeekVideoTargetPage) ([]storage.SeekVideoTarget, string, error)
}

type seekVideoRenditionResolver interface {
	ResolveSeekVideoRendition(context.Context, string, string) (storage.SeekVideoRendition, error)
}

// SetSeekVideoWorkers sizes the seek video lane. Values outside 1 to
// MaxSeekVideoWorkers keep the default. Call it before Recover starts any work.
func (service *Service) SetSeekVideoWorkers(total int) {
	if total < 1 || total > MaxSeekVideoWorkers {
		total = DefaultSeekVideoWorkers
	}
	service.seekVideoWorkers = make(chan struct{}, total)
}

// seekVideoKey is the one idempotency key of a rendition's seek video, shared
// by the walk and on-demand requests so they never duplicate work.
func seekVideoKey(renditionID string) string { return "presentation-seek-video-" + renditionID }

// scheduleMissingSeekVideos runs one pass of the VR seek video walk: one
// window of renditions after the cursor, wrapping after the last. A whole
// walk that requested nothing idles for presentationIdleInterval in the
// background loop; an explicit Recover always looks.
func (service *Service) scheduleMissingSeekVideos(ctx context.Context, background bool) error {
	lister, ok := service.repository.(seekVideoTargetLister)
	if service.generatedAssets == nil || !ok {
		return nil
	}
	service.mutex.Lock()
	idle := background && time.Now().Before(service.seekVideoIdleUntil)
	cursor := service.seekVideoCursor
	service.mutex.Unlock()
	if idle {
		return nil
	}
	targets, next, err := lister.ListSeekVideoTargetPage(ctx, storage.SeekVideoTargetPage{AfterRenditionID: cursor,
		Limit: seekVideoWindow, MaxTargets: seekVideoPageTargets})
	if err != nil {
		return fmt.Errorf("list missing seek videos: %w", err)
	}
	created := 0
	var failed error
	for _, target := range targets {
		launched, err := service.requestSeekVideo(ctx, target.LibraryID, target.BlobID, target.RenditionID)
		created += launched
		if err != nil {
			failed = err
		}
	}
	service.mutex.Lock()
	service.seekVideoCursor = next
	service.seekVideoWalkCreated = service.seekVideoWalkCreated || created > 0
	if next == "" {
		if !service.seekVideoWalkCreated {
			service.seekVideoIdleUntil = time.Now().Add(presentationIdleInterval)
		}
		service.seekVideoWalkCreated = false
	}
	service.mutex.Unlock()
	return failed
}

// RequestSeekVideo asks for the seek video of one rendition of a scene, in
// the background seek video lane, under the same eligibility and repair
// rules as the walk: a rendition of a second or more of video, and a failed
// seek video retried only below the automatic attempt limit. It returns
// without waiting. A rendition that already has one queued, running, or
// ready creates nothing.
func (service *Service) RequestSeekVideo(ctx context.Context, sceneID, renditionID string) error {
	resolver, ok := service.repository.(seekVideoRenditionResolver)
	if service.generatedAssets == nil || !ok {
		return ErrSeekVideoUnavailable
	}
	service.mutex.Lock()
	stopping := service.stopping
	service.mutex.Unlock()
	if stopping {
		return ErrServiceClosed
	}
	rendition, err := resolver.ResolveSeekVideoRendition(ctx, sceneID, renditionID)
	if err != nil {
		return err
	}
	_, err = service.requestSeekVideo(ctx, rendition.LibraryID, rendition.BlobID, rendition.RenditionID)
	return err
}

func (service *Service) requestSeekVideo(ctx context.Context, libraryID, blobID, renditionID string) (int, error) {
	asset, job, created, err := service.repository.RequestSeekAsset(ctx, libraryID, blobID, seekVideoKey(renditionID),
		storage.SeekAssetParameters{Kind: storage.SeekAssetVideo, RenditionID: renditionID})
	if err != nil {
		return 0, fmt.Errorf("request seek video for rendition %s: %w", renditionID, err)
	}
	return service.launchPresentationAsset(ctx, libraryID, asset, job, created)
}
