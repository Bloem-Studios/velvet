package storage

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// A completed Dolby Vision inspection whose configuration record was never
// read keeps dv_profile DolbyVisionUnprobed (-1, the column default for rows
// inspected before the record was parsed). DolbyVisionProbeFailed (-2) marks
// one the background read could not parse; both stay unknown to the planner,
// which tone-maps them for clients without every profile.
const (
	DolbyVisionUnprobed    int64 = -1
	DolbyVisionProbeFailed int64 = -2
)

// DolbyVisionConfiguration is a stream's Dolby Vision configuration record.
type DolbyVisionConfiguration struct {
	Profile, Level, Compatibility int64
}

// DolbyVisionProbeTarget is a file whose Dolby Vision profile is unknown,
// with the size and modification time it was seen with (a reader checks the
// file it opens against them).
type DolbyVisionProbeTarget struct {
	BlobID, SourceRoot, RelativePath string
	SizeBytes                        int64
	ModifiedAt                       time.Time
}

// SetInspectionDolbyVision stores the configuration read from a Dolby Vision
// blob whose completed inspection has none yet; it never replaces a known
// profile.
func (database *Database) SetInspectionDolbyVision(ctx context.Context, blobID string,
	configuration DolbyVisionConfiguration) error {
	profile := configuration.Profile
	if blobID == "" || (profile != DolbyVisionProbeFailed && (profile < 0 || profile > 20)) {
		return errors.New("invalid Dolby Vision configuration")
	}
	level, compatibility := configuration.Level, configuration.Compatibility
	if profile < 0 || level < 0 || level > 20 {
		level = -1
	}
	if profile < 0 || compatibility < 0 || compatibility > 15 {
		compatibility = -1
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE media_inspections
		SET dv_profile = ?, dv_level = ?, dv_compatibility = ?, updated_at = ?
		WHERE blob_id = ? AND status = ? AND hdr_format = ? AND dv_profile = ?`), profile, level, compatibility,
		formatTime(time.Now().UTC()), blobID, InspectionCompleted, "dolby_vision", DolbyVisionUnprobed); err != nil {
		return fmt.Errorf("store Dolby Vision configuration: %w", err)
	}
	return nil
}

// ListUnprobedDolbyVision returns up to limit Dolby Vision files after the
// blob ID after (in blob order), one available filesystem location each,
// whose profile was never read.
func (database *Database) ListUnprobedDolbyVision(ctx context.Context, after string,
	limit int) ([]DolbyVisionProbeTarget, error) {
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT inspection.blob_id, source.locator,
		location.relative_path, location.size_bytes, location.modified_at FROM media_inspections inspection
		JOIN file_locations location ON location.blob_id = inspection.blob_id
		JOIN library_sources source ON source.id = location.source_id
		WHERE inspection.status = ? AND inspection.hdr_format = ? AND inspection.dv_profile = ?
			AND inspection.blob_id > ? AND location.available = ? AND source.enabled = ? AND source.kind = ?
		ORDER BY inspection.blob_id, location.source_id, location.relative_path LIMIT ?`), InspectionCompleted,
		"dolby_vision", DolbyVisionUnprobed, after, true, true, LibrarySourceKindFilesystem, limit*4)
	if err != nil {
		return nil, fmt.Errorf("list unprobed Dolby Vision files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	targets := make([]DolbyVisionProbeTarget, 0)
	for rows.Next() {
		var target DolbyVisionProbeTarget
		var modifiedAt string
		if err := rows.Scan(&target.BlobID, &target.SourceRoot, &target.RelativePath, &target.SizeBytes,
			&modifiedAt); err != nil {
			return nil, fmt.Errorf("scan unprobed Dolby Vision file: %w", err)
		}
		if target.ModifiedAt, err = parseTime(modifiedAt); err != nil {
			return nil, fmt.Errorf("scan unprobed Dolby Vision file: %w", err)
		}
		if len(targets) > 0 && targets[len(targets)-1].BlobID == target.BlobID {
			continue
		}
		if len(targets) == limit {
			break
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list unprobed Dolby Vision files: %w", err)
	}
	return targets, nil
}
