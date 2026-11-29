package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// NominalFrameRateBackfillCursor is where the nominal frame rate backfill
// resumes: immersive renditions' blobs first (Phase 0), then the rest
// (Phase 1), each by blob ID.
type NominalFrameRateBackfillCursor struct {
	Phase   int
	AfterID string
}

// UnknownNominalFrameRate is stored when a re-probe finds no nominal frame
// rate, so the backfill does not look at that blob again (and a player treats
// the rate as unknown).
const UnknownNominalFrameRate = "0/0"

// NominalFrameRateBackfillIndex is the partial index of completed inspections
// without a nominal frame rate, in blob order: the backfill's pages read it,
// and it empties as the backfill proceeds. Its predicate is the page query's,
// with literal values, so the planner matches it.
const NominalFrameRateBackfillIndex = "media_inspections_nominal_frame_rate_backfill_idx"

const nominalFrameRateBackfillIndexSQL = `CREATE INDEX IF NOT EXISTS ` + NominalFrameRateBackfillIndex + `
	ON media_inspections (blob_id) WHERE nominal_frame_rate IS NULL AND status = 'completed'`

// nominalFrameRatePageSQL lists a page of the backfill: the index's predicate
// in literal form, then the blob cursor and the immersive (or not) filter.
// PostgreSQL chooses the partial index from its statistics.
func nominalFrameRatePageSQL(immersive string) string {
	return `SELECT mi.blob_id FROM media_inspections mi
		WHERE mi.nominal_frame_rate IS NULL AND mi.status = 'completed' AND mi.blob_id > ? AND ` + immersive + `
		ORDER BY mi.blob_id LIMIT ?`
}

// immersiveBlobSQL is true for a blob that one rendition of a non-flat
// presentation uses (anything but a flat mono picture).
const immersiveBlobSQL = `EXISTS (SELECT 1 FROM renditions r JOIN presentations p ON p.id = r.presentation_id
	WHERE r.blob_id = mi.blob_id AND (LOWER(p.projection) NOT IN ('', 'flat', 'rectilinear', '2d')
	OR LOWER(p.stereo_layout) NOT IN ('', 'mono', 'none', '2d')))`

// ListNominalFrameRateBackfillPage lists completed inspections recorded
// before the nominal frame rate was (nominal_frame_rate IS NULL), with their
// available locations: immersive renditions' blobs first, then the others,
// at most limit after the cursor. The next cursor is returned; Phase 2 means
// the walk is done.
func (database *Database) ListNominalFrameRateBackfillPage(ctx context.Context, cursor NominalFrameRateBackfillCursor,
	limit int) ([]InspectionWork, NominalFrameRateBackfillCursor, error) {
	if limit < 1 || limit > 500 {
		return nil, cursor, errors.New("nominal frame rate backfill page limit is invalid")
	}
	for cursor.Phase < 2 {
		immersive := immersiveBlobSQL
		if cursor.Phase == 1 {
			immersive = "NOT " + immersiveBlobSQL
		}
		rows, err := database.sql.QueryContext(ctx, database.bind(nominalFrameRatePageSQL(immersive)),
			cursor.AfterID, limit)
		if err != nil {
			return nil, cursor, fmt.Errorf("list nominal frame rate backfill: %w", err)
		}
		blobIDs := make([]string, 0, limit)
		for rows.Next() {
			var blobID string
			if err := rows.Scan(&blobID); err != nil {
				_ = rows.Close()
				return nil, cursor, fmt.Errorf("scan nominal frame rate backfill: %w", err)
			}
			blobIDs = append(blobIDs, blobID)
		}
		if err := rows.Close(); err != nil {
			return nil, cursor, fmt.Errorf("close nominal frame rate backfill: %w", err)
		}
		if len(blobIDs) == 0 {
			cursor = NominalFrameRateBackfillCursor{Phase: cursor.Phase + 1}
			continue
		}
		works := make([]InspectionWork, 0, len(blobIDs))
		for _, blobID := range blobIDs {
			locations, err := database.inspectionLocations(ctx, blobID)
			if err != nil {
				return nil, cursor, err
			}
			works = append(works, InspectionWork{BlobID: blobID, Locations: locations})
		}
		return works, NominalFrameRateBackfillCursor{Phase: cursor.Phase, AfterID: blobIDs[len(blobIDs)-1]}, nil
	}
	return nil, cursor, nil
}

// NominalFrameRateWork is a completed inspection still without a nominal frame
// rate, with its locations, for a one-file probe when its scene is opened. It
// returns ErrInspectionNotFound for a blob that has one, or no completed
// inspection.
func (database *Database) NominalFrameRateWork(ctx context.Context, blobID string) (InspectionWork, error) {
	var found int
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT 1 FROM media_inspections
		WHERE blob_id = ? AND status = 'completed' AND nominal_frame_rate IS NULL`), blobID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return InspectionWork{}, ErrInspectionNotFound
	}
	if err != nil {
		return InspectionWork{}, fmt.Errorf("find nominal frame rate work: %w", err)
	}
	locations, err := database.inspectionLocations(ctx, blobID)
	if err != nil {
		return InspectionWork{}, err
	}
	if len(locations) == 0 {
		// Every location is unavailable or on a disabled source: there is
		// nothing to probe until one is back.
		return InspectionWork{}, ErrInspectionNotFound
	}
	return InspectionWork{BlobID: blobID, Locations: locations}, nil
}

// inspectionLocations lists a blob's available, enabled locations an
// inspection may read, as ClaimPendingInspection does. A source with no
// absolute locator is disabled, so none of its locations is listed.
func (database *Database) inspectionLocations(ctx context.Context, blobID string) ([]InspectionLocation, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT ls.locator, fl.relative_path
		FROM file_locations fl JOIN library_sources ls ON ls.id = fl.source_id
		WHERE fl.blob_id = ? AND fl.available = ? AND ls.enabled = TRUE
		AND (ls.kind = ? OR (ls.kind = ? AND ls.system_managed=TRUE))
		ORDER BY fl.source_id, fl.relative_path`), blobID, true, LibrarySourceKindFilesystem, LibrarySourceKindObjectStore)
	if err != nil {
		return nil, fmt.Errorf("list media inspection locations: %w", err)
	}
	defer rows.Close()
	locations := make([]InspectionLocation, 0, 1)
	for rows.Next() {
		var location InspectionLocation
		if err := rows.Scan(&location.SourceRoot, &location.RelativePath); err != nil {
			return nil, fmt.Errorf("scan media inspection location: %w", err)
		}
		locations = append(locations, location)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate media inspection locations: %w", err)
	}
	return locations, nil
}

// SetInspectionNominalFrameRate records a completed inspection's nominal frame
// rate found by a re-probe, and nothing else: the rest of the inspection is
// left as it is. Only an inspection still without one is changed; an empty
// rate is stored as UnknownNominalFrameRate.
func (database *Database) SetInspectionNominalFrameRate(ctx context.Context, blobID, rate string) error {
	rate = strings.TrimSpace(rate)
	if rate == "" {
		rate = UnknownNominalFrameRate
	}
	if len(rate) > 40 {
		return errors.New("nominal frame rate is too long")
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE media_inspections SET nominal_frame_rate = ?
		WHERE blob_id = ? AND status = ? AND nominal_frame_rate IS NULL`), rate, blobID, InspectionCompleted); err != nil {
		return fmt.Errorf("record nominal frame rate: %w", err)
	}
	return nil
}
