package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// One filler job may use the background lane when generated-asset work is
// idle. Card views use a separate queue, with server and library limits
// counted from durable jobs across server processes.
const previewRefreshRequestFragment = `"previewRefresh":true`
const previewRefreshJobSQL = `request_json LIKE '%` + previewRefreshRequestFragment + `%'`

const (
	viewedPreviewsPerLibrary       = 2
	viewedPreviewsInFlight         = 4
	previewOnViewRequestFragment   = `"previewOnView":true`
	playbackPreviewRefreshFragment = `"playbackPreviewRefresh":true`
	previewOnViewJobSQL            = `request_json LIKE '%` + previewOnViewRequestFragment + `%'`
)

// JobRequestViewedPreview also recognizes replacements queued before card
// views and playback were written with distinct priorities.
func JobRequestViewedPreview(requestJSON string) bool {
	return strings.Contains(requestJSON, previewOnViewRequestFragment)
}

const previewRefreshBacklogSQL = `SELECT EXISTS (SELECT 1 FROM generated_assets asset
	JOIN operational_jobs job ON job.id=asset.job_id
	WHERE asset.status IN ('pending','running') AND job.status IN ('queued','running','cancelling')
	AND NOT job.` + previewRefreshJobSQL + `)`

const previewRefreshActiveSQL = `SELECT EXISTS (SELECT 1 FROM operational_jobs
	WHERE job_type='generated_asset' AND status IN ('queued','running','cancelling') AND ` + previewRefreshJobSQL + `)`

var ErrPreviewRefreshDeferred = errors.New("preview replacement is not eligible to queue")

func previewRefreshAvailable(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (bool, error) {
	var available bool
	if err := queryer.QueryRowContext(ctx, `SELECT NOT ((`+previewRefreshBacklogSQL+`) OR (`+
		previewRefreshActiveSQL+`))`).Scan(&available); err != nil {
		return false, fmt.Errorf("check preview refresh capacity: %w", err)
	}
	return available, nil
}

func isPreviewAssetType(assetType string) bool {
	return assetType == string(SeekAssetPreview) || assetType == string(SeekAssetStereoPreview)
}

// PreviewReplacementSource is the rendition and kind of a ready old montage
// requested for display. Only that kind of preview is requested by a card.
type PreviewReplacementSource struct {
	BlobID, RenditionID string
	Kind                SeekAssetKind
	DurationMS          int64
}

func (database *Database) PreviewReplacementSource(ctx context.Context, libraryID, assetID string) (PreviewReplacementSource, error) {
	sampling, err := database.previewSampling(ctx)
	if err != nil {
		return PreviewReplacementSource{}, err
	}
	var source PreviewReplacementSource
	err = database.sql.QueryRowContext(ctx, `SELECT asset.blob_id,rendition.id,asset.asset_type,rendition.duration_ms
		FROM generated_assets asset JOIN generated_asset_renditions link ON link.asset_id=asset.id
		JOIN renditions rendition ON rendition.id=link.rendition_id AND rendition.blob_id=asset.blob_id
		WHERE asset.library_id=$1 AND asset.id=$2 AND asset.status='ready'
		AND asset.asset_type IN ('preview','preview_stereo') AND asset.parameters_json LIKE '%"segmentStarts":%'
		AND asset.parameters_json NOT LIKE $3 AND rendition.duration_ms>=1000 AND rendition.video_codec<>''
		AND NOT EXISTS (
			SELECT 1 FROM generated_asset_renditions current_link JOIN generated_assets current ON current.id=current_link.asset_id
			WHERE current_link.rendition_id=rendition.id AND current.library_id=asset.library_id
			AND current.blob_id=asset.blob_id AND current.asset_type=asset.asset_type AND current.status='ready'
			AND current.parameters_json LIKE $3)
		ORDER BY rendition.id LIMIT 1`, libraryID, assetID, sampling.parameterPattern()).
		Scan(&source.BlobID, &source.RenditionID, &source.Kind, &source.DurationMS)
	if errors.Is(err, sql.ErrNoRows) {
		return PreviewReplacementSource{}, nil
	}
	return source, err
}

// Both writers take the same library lock before inspecting a rendition.
// An in-flight recipe is left to finish even if settings change. A request
// that promotes the same queued recipe may ignore only the job it replaces.
func reservePreviewReplacement(ctx context.Context, tx *sql.Tx, libraryID, blobID, renditionID, assetType string,
	parameters json.RawMessage, priority requestPriority, promotingJobID string) error {
	lock := func(key string) error {
		var locked bool
		if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, key).
			Scan(&locked); err != nil {
			return fmt.Errorf("reserve preview replacement: %w", err)
		}
		if !locked {
			return ErrPreviewRefreshDeferred
		}
		return nil
	}
	libraryLock := "preview-replacement:" + libraryID
	if priority.playbackPreviewRefresh {
		// Playback waits for a concurrent card request to finish enrolling.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, libraryLock); err != nil {
			return fmt.Errorf("reserve playback preview replacement: %w", err)
		}
	} else if err := lock(libraryLock); err != nil {
		return err
	}
	sampling, err := previewSamplingFrom(ctx, tx)
	if err != nil {
		return err
	}
	if !strings.Contains(string(parameters), `"previewWindow":"`+sampling.key()+`"`) {
		return ErrPreviewRefreshDeferred
	}
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM generated_asset_renditions link JOIN generated_assets asset ON asset.id=link.asset_id
		WHERE link.rendition_id=$1 AND asset.library_id=$2 AND asset.blob_id=$3
		AND asset.asset_type=$4 AND asset.status='ready' AND asset.parameters_json NOT LIKE $5
		AND (NOT $6 OR asset.parameters_json LIKE '%"segmentStarts":%'))
		AND NOT EXISTS (
			SELECT 1 FROM generated_asset_renditions link JOIN generated_assets asset ON asset.id=link.asset_id
			LEFT JOIN operational_jobs job ON job.id=asset.job_id
			WHERE link.rendition_id=$1 AND asset.library_id=$2 AND asset.blob_id=$3
			AND ((asset.asset_type IN ('preview','preview_stereo') AND asset.parameters_json LIKE '%"segmentStarts":%'
				AND asset.status IN ('pending','running') AND job.status IN ('queued','running','cancelling') AND job.id<>$7)
			OR (asset.asset_type=$4 AND asset.status='ready' AND asset.parameters_json LIKE $5)))`,
		renditionID, libraryID, blobID, assetType, sampling.parameterPattern(), priority.interactive(), promotingJobID).
		Scan(&eligible)
	if err != nil {
		return fmt.Errorf("check preview replacement eligibility: %w", err)
	}
	if !eligible {
		return ErrPreviewRefreshDeferred
	}
	if priority.playbackPreviewRefresh {
		return nil
	}
	if priority.rank == rankViewedPreview {
		if err := lock("viewed-preview-capacity"); err != nil {
			return err
		}
		const active = `FROM operational_jobs WHERE job_type='generated_asset'
			AND status IN ('queued','running','cancelling') AND ` + interactiveAssetJobSQL + ` AND ` + previewOnViewJobSQL
		var room bool
		err := tx.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM (SELECT 1 `+active+` LIMIT $1) server_slots) < $1 AND
			(SELECT COUNT(*) FROM (SELECT 1 `+active+` AND library_id=$2 LIMIT $3) library_slots) < $3`,
			viewedPreviewsInFlight, libraryID, viewedPreviewsPerLibrary).Scan(&room)
		if err == nil && !room {
			return ErrPreviewRefreshDeferred
		}
		return err
	}
	if err := lock("preview-refresh"); err != nil {
		return err
	}
	available, err := previewRefreshAvailable(ctx, tx)
	if err == nil && !available {
		return ErrPreviewRefreshDeferred
	}
	return err
}

func previewRefreshBacklogged(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (bool, error) {
	var backlogged bool
	err := queryer.QueryRowContext(ctx, previewRefreshBacklogSQL).Scan(&backlogged)
	return backlogged, err
}

// A failed replacement can outlive the job that recorded its priority.
func wasPreviewReplacement(ctx context.Context, tx *sql.Tx, asset GeneratedAsset) (bool, error) {
	if !strings.Contains(string(asset.Parameters), `"previewWindow":`) {
		return false, nil
	}
	var replacement bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM generated_asset_renditions link
		JOIN generated_asset_renditions earlier_link ON earlier_link.rendition_id=link.rendition_id
		JOIN generated_assets earlier ON earlier.id=earlier_link.asset_id
		WHERE link.asset_id=$1 AND earlier.library_id=$2 AND earlier.blob_id=$3 AND earlier.asset_type=$4
		AND earlier.created_at<$5 AND earlier.status='ready')`,
		asset.ID, asset.LibraryID, asset.BlobID, asset.Type, formatTime(asset.CreatedAt)).Scan(&replacement)
	return replacement, err
}

// previewReadPreferenceSQL favors a ready asset of the current recipe, then
// any ready montage, then the latest explicit clip or unfinished montage.
// Explicit clip requests still replace other explicit clips by creation date.
// Other seek slots also use creation order alone. recipe.current_window is supplied by
// the containing query.
func previewReadPreferenceSQL(alias string) string {
	return `CASE WHEN ` + alias + `.asset_type NOT IN ('preview','preview_stereo') THEN 0
		WHEN ` + alias + `.generator_version='` + explicitPreviewGeneratorVersion + `'
			AND ` + alias + `.parameters_json NOT LIKE '%"segmentStarts":%' THEN 1
		WHEN ` + alias + `.status='ready'
			THEN CASE WHEN ` + alias + `.parameters_json LIKE recipe.current_window THEN 3 ELSE 2 END
		ELSE 0 END`
}

func newestSeekAssetSQL(assetLink string) string {
	return `AND NOT EXISTS (SELECT 1 FROM generated_assets newer
		JOIN generated_asset_renditions newer_link ON newer_link.asset_id=newer.id
		WHERE newer.library_id=asset.library_id AND newer_link.rendition_id=` + assetLink + `
		AND newer.asset_type=asset.asset_type AND (asset.asset_type NOT IN ('preview','preview_stereo') OR newer.blob_id=asset.blob_id)
		AND (` + previewReadPreferenceSQL("newer") + `,newer.created_at,newer.id)>
			(` + previewReadPreferenceSQL("asset") + `,asset.created_at,asset.id))`
}
