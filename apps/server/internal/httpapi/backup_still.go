package httpapi

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/coverpick"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A backup still stands in for a scene's cover while the
// frame-cover gate holds it: a frame the picker chose from the scene's ready
// scrubber sprite, cut in Go from the sprite JPEG. It never decodes video and
// never queues a job; a missing sprite file is not repaired from here.

// artworkWaitingResponse says a scene's cover is held while an agent's may
// still come. BackupURL is the backup still to show, or "" for
// a neutral placeholder (the scene has no ready sprite yet, or no usable
// frame in it). It is versioned by the sprite's revision.
type artworkWaitingResponse struct {
	BackupURL string `json:"backupUrl"`
}

func toArtworkWaitingResponse(libraryID string, wait *storage.SceneCoverWait) *artworkWaitingResponse {
	if wait == nil {
		return nil
	}
	result := &artworkWaitingResponse{}
	if wait.SpriteAssetID != "" && wait.SpriteChecksum != "" {
		result.BackupURL = backupStillURL(libraryID, wait.SpriteAssetID, wait.SpriteChecksum)
	}
	return result
}

func backupStillURL(libraryID, spriteAssetID, spriteChecksum string) string {
	return "/api/v1/libraries/" + libraryID + "/generated-assets/" + spriteAssetID + "/backup-still?v=" +
		url.QueryEscape(spriteChecksum)
}

// maxBackupStillSpritePixels bounds the sprite sheet decoded for a backup
// still: the largest sprite the presentation recipe writes is far smaller.
const maxBackupStillSpritePixels = 64 << 20

func (handler *Handler) serveBackupStill(response http.ResponseWriter, request *http.Request) {
	if !handler.requireImageGallery(response, request, CommandReadCatalog) {
		return
	}
	libraryID, spriteAssetID := request.PathValue("libraryId"), request.PathValue("assetId")
	notFound := func() {
		writeAPIError(response, request, http.StatusNotFound, "asset_not_found", "Backup still was not found.")
	}
	source, err := handler.imageGalleries.LoadBackupStillSource(request.Context(), libraryID, spriteAssetID)
	if errors.Is(err, storage.ErrBackupStillUnavailable) {
		notFound()
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "asset_delivery_unavailable",
			"Managed asset storage is temporarily unavailable.")
		return
	}
	if source.Picked && source.StillStorageKey == "" {
		// Every tile was dropped for this revision: the placeholder stays.
		notFound()
		return
	}
	var file *assetstore.File
	if source.Picked {
		file, err = handler.managedAssets.Open(request.Context(), source.StillStorageKey)
		if errors.Is(err, os.ErrNotExist) {
			// The still's file was lost: it is cut again from the sprite.
			source.Picked, err = false, nil
		}
		if err != nil {
			writeAPIError(response, request, http.StatusServiceUnavailable, "asset_delivery_unavailable",
				"Managed asset storage is temporarily unavailable.")
			return
		}
	}
	if !source.Picked {
		key, checksum, picked, pickErr := handler.pickBackupStill(request, spriteAssetID, source)
		if errors.Is(pickErr, os.ErrNotExist) {
			// The sprite file is gone: the placeholder, and nothing queued.
			notFound()
			return
		}
		if pickErr != nil {
			writeAPIError(response, request, http.StatusServiceUnavailable, "asset_delivery_unavailable",
				"Managed asset storage is temporarily unavailable.")
			return
		}
		if !picked {
			notFound()
			return
		}
		source.StillStorageKey, source.StillChecksum = key, checksum
		file, err = handler.managedAssets.Open(request.Context(), source.StillStorageKey)
		if errors.Is(err, os.ErrNotExist) {
			notFound()
			return
		}
		if err != nil {
			writeAPIError(response, request, http.StatusServiceUnavailable, "asset_delivery_unavailable",
				"Managed asset storage is temporarily unavailable.")
			return
		}
	}
	defer file.Close()
	etag := `"` + source.StillChecksum + `"`
	response.Header().Set("ETag", etag)
	if etagMatches(request.Header.Get("If-None-Match"), etag) {
		response.WriteHeader(http.StatusNotModified)
		return
	}
	serveManagedFile(response, request, file, source.StillStorageKey)
}

// pickBackupStill picks the still of source's sprite revision, publishes it
// to managed storage and records it. picked is false when every tile was
// dropped, which is recorded too, so the sprite is not decoded again.
func (handler *Handler) pickBackupStill(request *http.Request, spriteAssetID string,
	source storage.BackupStillSource) (string, string, bool, error) {
	ctx := request.Context()
	file, err := handler.managedAssets.Open(ctx, source.SpriteStorageKey)
	if err != nil {
		return "", "", false, err
	}
	defer file.Close()
	encoded, err := io.ReadAll(io.LimitReader(file, 64<<20))
	if err != nil {
		return "", "", false, err
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(encoded))
	if err != nil || config.Width*config.Height > maxBackupStillSpritePixels {
		return "", "", false, os.ErrNotExist
	}
	sprite, err := jpeg.Decode(bytes.NewReader(encoded))
	if err != nil {
		return "", "", false, os.ErrNotExist
	}
	tiles := coverpick.SpriteTiles(int(source.Columns), int(source.Rows), int(source.Width), int(source.Height),
		source.IntervalMS, source.DurationMS)
	tile, found := coverpick.PickTile(sprite, tiles)
	if !found {
		return "", "", false, handler.imageGalleries.RecordBackupStill(ctx, spriteAssetID, source.SpriteChecksum,
			"", "", 0)
	}
	cutter, ok := sprite.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return "", "", false, os.ErrNotExist
	}
	staged, err := os.CreateTemp("", "backup-still-*.jpg")
	if err != nil {
		return "", "", false, err
	}
	defer os.Remove(staged.Name())
	encodeErr := jpeg.Encode(staged, cutter.SubImage(tile.Rect), &jpeg.Options{Quality: 85})
	closeErr := staged.Close()
	if encodeErr != nil {
		return "", "", false, encodeErr
	}
	if closeErr != nil {
		return "", "", false, closeErr
	}
	published, err := handler.managedAssets.Publish(ctx, backupStillKey(spriteAssetID, source.SpriteChecksum),
		staged.Name())
	if err != nil {
		return "", "", false, err
	}
	if err := handler.imageGalleries.RecordBackupStill(ctx, spriteAssetID, source.SpriteChecksum, published.Key,
		published.SHA256, tile.TimestampMS); err != nil {
		return "", "", false, err
	}
	return published.Key, published.SHA256, true, nil
}

// backupStillKey names a sprite revision's backup still in managed storage.
func backupStillKey(spriteAssetID, spriteChecksum string) string {
	revision := strings.Map(func(character rune) rune {
		if character >= '0' && character <= '9' || character >= 'a' && character <= 'f' {
			return character
		}
		return -1
	}, strings.ToLower(spriteChecksum))
	if len(revision) > 16 {
		revision = revision[:16]
	}
	return "backup-still-" + spriteAssetID + "-" + revision + ".jpg"
}
