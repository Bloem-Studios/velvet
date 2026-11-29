package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A clip thumbnail is the frame at a saved clip's start, shown
// where clips are listed. Clips are user data that Core never stores, so the
// thumbnail knows nothing of the clip: it is a thumbnail asset of the scene's
// file, keyed only by that file, the moment and the output size, like a
// marker's frame. Two clips at the same moment of a scene, whoever saved
// them, share one thumbnail, and nothing in it names a clip or an account.
//
// It is the ordinary thumbnail recipe (the frame grab covers and marker
// frames use), so hardware decoding, the per-device breakers and quarantine,
// and the software fallback apply unchanged. It follows the scene's file: a
// new file is a new blob with its own thumbnails. Nothing generic retires the
// old blob's (they are not linked to a rendition, and the superseded-generator
// prune keeps ready assets), so the retention pass does: see
// PruneClipThumbnails, which also bounds how many one file keeps.
const (
	ClipThumbnailRecipeVersion = "clip-thumbnail-v1"
	ClipThumbnailWidth         = 640
	ClipThumbnailHeight        = 360
)

// ClipThumbnailParameters is the thumbnail of the moment startMS: the exact
// millisecond, never rounded, as marker frames and a person's chosen frame
// are not. It is an interactive request that keeps queued background
// thumbnails of the same file, such as an automatic cover, in their queue.
func ClipThumbnailParameters(startMS int64) ThumbnailParameters {
	return ThumbnailParameters{Width: ClipThumbnailWidth, Height: ClipThumbnailHeight, TimestampMS: startMS,
		RecipeVersion: ClipThumbnailRecipeVersion, Interactive: true, KeepQueuedBackground: true}
}

// RegenerateClipThumbnail makes clip thumbnail assetID again (stale, failed,
// or ready with its file lost), interactively. Making an asset again queues
// only that asset's own job and never supersedes another asset's queued
// work, so the file's queued background thumbnails, such as an automatic
// cover, stay queued as they do beside its first request.
func (database *Database) RegenerateClipThumbnail(ctx context.Context, libraryID, assetID,
	idempotencyKey string) (GeneratedAsset, Job, bool, error) {
	return database.regenerateThumbnail(ctx, libraryID, assetID, idempotencyKey, priorityInteractive,
		time.Time{}, nil)
}

// ClipThumbnailSource is the file a scene's clip thumbnails are taken from:
// the scene's first rendition with a readable copy, the one its cover frame
// comes from.
type ClipThumbnailSource struct {
	LibraryID, SceneID, RenditionID, BlobID string
	DurationMS                              int64
}

// ResolveClipThumbnailSource finds sceneID's clip thumbnail source. A scene
// that does not exist, or has no readable copy now, is
// ErrGeneratedAssetNotFound.
func (database *Database) ResolveClipThumbnailSource(ctx context.Context, sceneID string) (ClipThumbnailSource, error) {
	sceneID = strings.TrimSpace(sceneID)
	if !isUUID(sceneID) {
		return ClipThumbnailSource{}, ErrGeneratedAssetNotFound
	}
	source := ClipThumbnailSource{SceneID: sceneID}
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT s.library_id,r.id,r.blob_id,
		GREATEST(r.duration_ms,0) FROM scenes s JOIN editions e ON e.scene_id=s.id
		JOIN presentations p ON p.edition_id=e.id JOIN renditions r ON r.presentation_id=p.id
		WHERE s.id=? AND EXISTS (SELECT 1 FROM file_locations location
			JOIN library_sources source ON source.id=location.source_id
			WHERE location.library_id=s.library_id AND location.blob_id=r.blob_id
			AND location.available=TRUE AND source.enabled=TRUE)
		ORDER BY e.position,p.position,r.position,r.id LIMIT 1`), sceneID).Scan(&source.LibraryID,
		&source.RenditionID, &source.BlobID, &source.DurationMS)
	if errors.Is(err, sql.ErrNoRows) {
		return ClipThumbnailSource{}, ErrGeneratedAssetNotFound
	}
	if err != nil {
		return ClipThumbnailSource{}, fmt.Errorf("resolve clip thumbnail source: %w", err)
	}
	return source, nil
}

// FindClipThumbnail is the clip thumbnail of startMS in source, if one was
// ever requested, without requesting one.
func (database *Database) FindClipThumbnail(ctx context.Context, source ClipThumbnailSource,
	startMS int64) (GeneratedAsset, bool, error) {
	var blobSHA string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT sha256 FROM media_blobs WHERE id=?`),
		source.BlobID).Scan(&blobSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return GeneratedAsset{}, false, nil
	}
	if err != nil {
		return GeneratedAsset{}, false, fmt.Errorf("find clip thumbnail source: %w", err)
	}
	asset, err := scanGeneratedAsset(database.sql.QueryRowContext(ctx, database.bind(`SELECT `+
		generatedAssetColumns+` FROM generated_assets WHERE library_id=? AND identity_digest=?`),
		source.LibraryID, thumbnailIdentityDigest(blobSHA, clipThumbnailIdentity(startMS))))
	if errors.Is(err, sql.ErrNoRows) {
		return GeneratedAsset{}, false, nil
	}
	if err != nil {
		return GeneratedAsset{}, false, fmt.Errorf("find clip thumbnail: %w", err)
	}
	return asset, true, nil
}

// clipThumbnailIdentity is the stored identity of startMS's clip thumbnail:
// exactly what RequestThumbnail stores for ClipThumbnailParameters.
func clipThumbnailIdentity(startMS int64) json.RawMessage {
	return thumbnailIdentity(ClipThumbnailParameters(startMS))
}

// thumbnailIdentity is the stored identity of a thumbnail request; who asked
// and at what priority are not part of it.
func thumbnailIdentity(params ThumbnailParameters) json.RawMessage {
	parameters, _ := json.Marshal(thumbnailIdentityParameters{Width: params.Width, Height: params.Height,
		TimestampMS: params.TimestampMS, RecipeVersion: params.RecipeVersion, Framing: params.Framing,
		PickFromMS: params.PickFromMS, PickDurationMS: params.PickDurationMS,
		Format: params.Format, NoUpscale: params.NoUpscale, Crop: params.Crop, Square: params.Square})
	return parameters
}

// thumbnailIdentityDigest is a thumbnail's identity digest: its source's
// bytes, the generator and the stored identity.
func thumbnailIdentityDigest(blobSHA string, parameters json.RawMessage) string {
	digest := sha256.Sum256([]byte(blobSHA + "\x00thumbnail\x00" + thumbnailGeneratorVersion + "\x00" + string(parameters)))
	return hex.EncodeToString(digest[:])
}
