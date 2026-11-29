package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ProcessingCounts summarize durable work; inventory completion is independent.
type ProcessingCounts struct {
	Pending int64 `json:"pending"`
	Running int64 `json:"running"`
	Ready   int64 `json:"ready"`
	Failed  int64 `json:"failed"`
}

type ProcessingFailure struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type LibraryProcessingSummary struct {
	Inspections ProcessingCounts    `json:"inspections"`
	Thumbnails  ProcessingCounts    `json:"thumbnails"`
	Failures    []ProcessingFailure `json:"failures"`
}

var ErrInspectionNotRetryable = errors.New("inspection is not failed")

// RetryLibraryInspection is an explicit operator retry, not part of an unchanged rescan.
// It requeues a failed inspection, or a pending one whose attempts are spent
// (which would otherwise never be claimed), with its attempts reset.
func (database *Database) RetryLibraryInspection(ctx context.Context, libraryID, blobID string) error {
	if _, err := database.GetLibrary(ctx, libraryID); err != nil {
		return err
	}
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE media_inspections SET
		status='pending',attempt_count=0,error_code=NULL,error_message=NULL,started_at=NULL,
		inspected_at=NULL,updated_at=? WHERE blob_id=? AND (status='failed' OR
		(status='pending' AND attempt_count>=?)) AND EXISTS (
		SELECT 1 FROM file_locations fl JOIN library_sources ls ON ls.id=fl.source_id
		WHERE fl.blob_id=media_inspections.blob_id AND fl.library_id=? AND fl.available=TRUE
		AND ls.enabled=TRUE AND ls.system_managed=FALSE AND ls.kind='filesystem')`), formatTime(time.Now().UTC()), blobID,
		AutomaticInspectionAttemptLimit, libraryID)
	if err != nil {
		return fmt.Errorf("retry media inspection: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 1 {
		return nil
	}
	var state string
	err = database.sql.QueryRowContext(ctx, database.bind(`SELECT mi.status`+libraryInspectionScope+` AND mi.blob_id=?`), libraryID, blobID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInspectionNotFound
	}
	if err != nil {
		return err
	}
	if state == "pending" || state == "running" {
		return nil
	}
	return ErrInspectionNotRetryable
}

const libraryInspectionScope = ` FROM media_inspections mi WHERE EXISTS (
	SELECT 1 FROM file_locations fl JOIN library_sources ls ON ls.id=fl.source_id
	WHERE fl.blob_id=mi.blob_id AND fl.library_id=? AND fl.available=TRUE
	AND ls.enabled=TRUE AND ls.system_managed=FALSE AND ls.kind='filesystem')`

// One selected cover per eligible scene, including covers not yet admitted to the queue.
const libraryCoverScope = ` FROM scenes s
	LEFT JOIN catalog_artwork_bindings b ON b.library_id=s.library_id AND b.target_kind='scene'
		AND b.target_id=s.id AND b.role='cover'
	LEFT JOIN generated_assets a ON a.id=b.asset_id AND a.library_id=s.library_id
	WHERE s.library_id=? AND EXISTS (SELECT 1 FROM editions e
		JOIN presentations p ON p.edition_id=e.id JOIN renditions r ON r.presentation_id=p.id
		WHERE e.scene_id=s.id AND r.video_codec<>'' AND r.duration_ms>=1000
		AND (EXISTS (SELECT 1 FROM file_locations fl JOIN library_sources ls ON ls.id=fl.source_id
			WHERE fl.blob_id=r.blob_id AND fl.library_id=s.library_id AND fl.available=TRUE
			AND ls.enabled=TRUE AND ls.system_managed=FALSE AND ls.kind='filesystem')
		OR EXISTS (SELECT 1 FROM archive_image_locations ail
			JOIN file_locations fl ON fl.id=ail.archive_location_id
			JOIN library_sources ls ON ls.id=ail.source_id
			WHERE ail.member_blob_id=r.blob_id AND ail.library_id=s.library_id
			AND ail.available=TRUE AND fl.available=TRUE AND ls.enabled=TRUE
			AND ls.system_managed=FALSE AND ls.kind='filesystem')))`

func (database *Database) GetLibraryProcessing(ctx context.Context, libraryID string) (LibraryProcessingSummary, error) {
	result := LibraryProcessingSummary{Failures: []ProcessingFailure{}}
	if _, err := database.GetLibrary(ctx, libraryID); err != nil {
		return result, err
	}
	for _, query := range []struct {
		sql    string
		counts *ProcessingCounts
	}{
		{`SELECT mi.status,COUNT(*)` + libraryInspectionScope + ` GROUP BY mi.status`, &result.Inspections},
		{`SELECT COALESCE(a.status,'pending'),COUNT(*)` + libraryCoverScope + ` GROUP BY a.status`, &result.Thumbnails},
	} {
		rows, err := database.sql.QueryContext(ctx, database.bind(query.sql), libraryID)
		if err != nil {
			return result, fmt.Errorf("count library processing: %w", err)
		}
		for rows.Next() {
			var state string
			var count int64
			if err := rows.Scan(&state, &count); err != nil {
				_ = rows.Close()
				return result, err
			}
			switch state {
			case "pending", "stale":
				query.counts.Pending += count
			case "running":
				query.counts.Running += count
			case "completed", "ready":
				query.counts.Ready += count
			case "failed":
				query.counts.Failed += count
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return result, err
		}
		if err := rows.Close(); err != nil {
			return result, err
		}
	}
	// Bounded details, never a full catalog hydration. Each retry addresses one durable item.
	for _, query := range []struct{ kind, sql string }{
		{"inspection", `SELECT mi.blob_id,COALESCE(mi.error_code,''),COALESCE(mi.error_message,'')` + libraryInspectionScope + ` AND mi.status='failed' ORDER BY mi.blob_id LIMIT 20`},
		{"thumbnail", `SELECT DISTINCT a.id,COALESCE(a.error_code,''),COALESCE(a.error_message,'')` + libraryCoverScope + ` AND a.status='failed' ORDER BY a.id LIMIT 20`},
	} {
		rows, err := database.sql.QueryContext(ctx, database.bind(query.sql), libraryID)
		if err != nil {
			return result, fmt.Errorf("list processing failures: %w", err)
		}
		for rows.Next() {
			failure := ProcessingFailure{Kind: query.kind}
			if err := rows.Scan(&failure.ID, &failure.Code, &failure.Message); err != nil {
				_ = rows.Close()
				return result, err
			}
			result.Failures = append(result.Failures, failure)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return result, err
		}
		if err := rows.Close(); err != nil {
			return result, err
		}
	}
	return result, nil
}
