package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Clip thumbnails are made on demand when a list of clips
// shows one: the frame at the clip's start in the scene's file, at
// interactive priority like a person's other requests, never by the
// background walk. The asset knows only the file, the moment and the size
// (storage.ClipThumbnailParameters), so whoever asks gets the same one. New
// ones are bounded per account and per server (clip_thumbnail_quota.go).

// ErrClipThumbnailUnavailable is a server that cannot make clip thumbnails.
var ErrClipThumbnailUnavailable = errors.New("clip thumbnails are unavailable")

// clipThumbnailRepository finds a scene's clip thumbnail source and an
// existing clip thumbnail without requesting one.
type clipThumbnailRepository interface {
	ResolveClipThumbnailSource(context.Context, string) (storage.ClipThumbnailSource, error)
	FindClipThumbnail(context.Context, storage.ClipThumbnailSource, int64) (storage.GeneratedAsset, bool, error)
	RegenerateClipThumbnail(context.Context, string, string, string) (storage.GeneratedAsset, storage.Job, bool, error)
}

// ClipThumbnail is sceneID's clip thumbnail at startMS for account (the
// caller's account digest, counted by the bounds and never stored). A ready one is returned as it is unless contentLost says its file
// was found missing; a queued or running one is returned to wait for; one
// that failed past the automatic attempt limit is returned as failed. Any
// other is requested or made again, interactively.
//
// A scene that does not exist, has no readable copy or has no known duration
// yet (its file is not inspected, so no moment can be checked against it) is
// storage.ErrGeneratedAssetNotFound; a moment outside [0, duration) is
// storage.ErrGeneratedAssetInvalid. A request that would queue work beyond the
// bounds is a *ClipThumbnailQuotaError and queues nothing.
func (service *Service) ClipThumbnail(ctx context.Context, account, sceneID string, startMS int64,
	contentLost bool) (storage.GeneratedAsset, error) {
	repository, ok := service.repository.(clipThumbnailRepository)
	if !ok {
		return storage.GeneratedAsset{}, ErrClipThumbnailUnavailable
	}
	if startMS < 0 {
		return storage.GeneratedAsset{}, storage.ErrGeneratedAssetInvalid
	}
	source, err := repository.ResolveClipThumbnailSource(ctx, sceneID)
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	if source.DurationMS <= 0 {
		return storage.GeneratedAsset{}, storage.ErrGeneratedAssetNotFound
	}
	if startMS >= source.DurationMS {
		return storage.GeneratedAsset{}, storage.ErrGeneratedAssetInvalid
	}
	existing, found, err := repository.FindClipThumbnail(ctx, source, startMS)
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	if found && !clipThumbnailNeedsWork(existing, contentLost) {
		return existing, nil
	}
	release, retryAfter, reserved := service.clipThumbnailRequests.reserve(account, time.Now())
	if !reserved {
		return storage.GeneratedAsset{}, &ClipThumbnailQuotaError{RetryAfter: retryAfter}
	}
	// The place goes back unless this request queued new work, including when
	// the request panics, so a failure never holds a window's place.
	keepPlace := false
	defer func() {
		if !keepPlace {
			release()
		}
	}()
	var asset storage.GeneratedAsset
	_, created, err := service.admit(func() (job storage.Job, created bool, err error) {
		if found {
			// The key names this asset's state, so a later loss or failure is
			// a new repair rather than a replay of this one.
			key := fmt.Sprintf("clip-thumbnail-repair-%s-%d-%d", existing.ID, existing.AttemptCount,
				existing.UpdatedAt.UnixNano())
			asset, job, created, err = repository.RegenerateClipThumbnail(ctx, source.LibraryID, existing.ID, key)
			return job, created, err
		}
		asset, job, created, err = service.repository.RequestThumbnail(ctx, source.LibraryID, source.BlobID,
			fmt.Sprintf("clip-thumbnail-%s-%d", source.BlobID, startMS), storage.ClipThumbnailParameters(startMS))
		return job, created, err
	})
	if err != nil {
		return storage.GeneratedAsset{}, err
	}
	// Only a request that queued the work keeps its place; one that found
	// another request made it meanwhile gives it back.
	keepPlace = created
	return asset, nil
}

// clipThumbnailNeedsWork reports whether an existing clip thumbnail must be
// requested again: it is stale, it failed within the automatic attempt
// limit, or it is ready but its file is lost.
func clipThumbnailNeedsWork(asset storage.GeneratedAsset, contentLost bool) bool {
	switch asset.Status {
	case string(storage.GeneratedAssetReady):
		return contentLost
	case string(storage.GeneratedAssetPending), string(storage.GeneratedAssetRunning):
		return false
	case string(storage.GeneratedAssetFailed):
		return asset.AttemptCount < storage.AutomaticPresentationAssetAttemptLimit
	}
	return true
}
