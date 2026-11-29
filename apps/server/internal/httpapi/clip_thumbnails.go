package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"strconv"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A clip thumbnail is the frame at a saved clip's start,
// addressed by the scene and the moment, never by the clip: clips are user
// data Core never stores, and the image is the same for every clip at that
// moment, whoever saved it. It is read like the scene's other images (the
// catalog read command and the images policy), and made on demand: a request
// for one that is not ready queues it interactively and answers
// asset_generating with Retry-After until it is.

// clipThumbnailMaker is the job service's on-demand clip thumbnail.
type clipThumbnailMaker interface {
	ClipThumbnail(ctx context.Context, account, sceneID string, startMS int64,
		contentLost bool) (storage.GeneratedAsset, error)
}

func (handler *Handler) serveClipThumbnail(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalogScene)
	if !ok {
		return
	}
	value := request.PathValue("startMs")
	startMS, err := strconv.ParseInt(value, 10, 64)
	// One spelling per moment, so one moment is one cached image.
	if err != nil || startMS < 0 || strconv.FormatInt(startMS, 10) != value {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The clip start must be a whole number of milliseconds.")
		return
	}
	maker, ok := handler.jobs.(clipThumbnailMaker)
	if !ok || handler.jobs == nil || handler.imageGalleries == nil || handler.managedAssets == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "clip_thumbnail_unavailable",
			"Clip thumbnails are unavailable.")
		return
	}
	// New thumbnails are bounded per account, whichever of its credentials
	// or its browser session asks.
	account := PrincipalIdentityDigest(principal)
	sceneID := request.PathValue("sceneId")
	contentLost := false
	for {
		asset, err := maker.ClipThumbnail(request.Context(), account, sceneID, startMS, contentLost)
		if err != nil {
			writeClipThumbnailError(response, request, err)
			return
		}
		switch asset.Status {
		case string(storage.GeneratedAssetPending), string(storage.GeneratedAssetRunning):
			writeClipThumbnailGenerating(response, request)
			return
		case string(storage.GeneratedAssetReady):
		default:
			// Failed past its automatic attempts: the list shows its placeholder.
			writeClipThumbnailNotFound(response, request)
			return
		}
		content, err := handler.imageGalleries.ResolveGeneratedAssetContent(request.Context(), asset.LibraryID, asset.ID)
		if err != nil || content.Status != string(storage.GeneratedAssetReady) || content.StorageKey == "" {
			writeClipThumbnailNotFound(response, request)
			return
		}
		file, err := handler.managedAssets.Open(request.Context(), content.StorageKey)
		if errors.Is(err, os.ErrNotExist) && !contentLost {
			// The file was lost: it is made again, as on any first view.
			contentLost = true
			continue
		}
		if err != nil {
			writeAPIError(response, request, http.StatusServiceUnavailable, "asset_delivery_unavailable",
				"Managed asset storage is temporarily unavailable.")
			return
		}
		defer file.Close()
		if content.Checksum != "" {
			etag := `"` + content.Checksum + `"`
			response.Header().Set("ETag", etag)
			response.Header().Set("Cache-Control", "private, max-age=300")
			if etagMatches(request.Header.Get("If-None-Match"), etag) {
				response.WriteHeader(http.StatusNotModified)
				return
			}
		}
		serveManagedFile(response, request, file, content.StorageKey)
		return
	}
}

func writeClipThumbnailError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrGeneratedAssetNotFound):
		writeClipThumbnailNotFound(response, request)
	case errors.Is(err, storage.ErrGeneratedAssetInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The clip start is outside the scene.")
	case errors.Is(err, jobservice.ErrClipThumbnailQuota):
		retryAfter := jobservice.ClipThumbnailWindow
		var quota *jobservice.ClipThumbnailQuotaError
		if errors.As(err, &quota) && quota.RetryAfter > 0 {
			retryAfter = quota.RetryAfter
		}
		response.Header().Set("Retry-After", strconv.FormatInt(int64(math.Ceil(retryAfter.Seconds())), 10))
		writeAPIError(response, request, http.StatusTooManyRequests, "clip_thumbnail_quota_exceeded",
			"Too many clip thumbnails were requested; try again later.")
	default:
		writeAPIError(response, request, http.StatusServiceUnavailable, "clip_thumbnail_unavailable",
			"Clip thumbnails are unavailable.")
	}
}

func writeClipThumbnailNotFound(response http.ResponseWriter, request *http.Request) {
	writeAPIError(response, request, http.StatusNotFound, "asset_not_found", "The clip thumbnail was not found.")
}

// writeClipThumbnailGenerating answers a clip thumbnail that is being made.
// The answer is never stored, so asking again reaches the server.
func writeClipThumbnailGenerating(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Retry-After", "2")
	response.Header().Set("Cache-Control", "no-store")
	writeAPIError(response, request, http.StatusNotFound, "asset_generating", "The clip thumbnail is being made.")
}
