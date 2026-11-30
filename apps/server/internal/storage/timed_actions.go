package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/timedactions"
)

const maxTimedActionCandidates = 20

// MaxTimedActionVariants bounds the scripts one axis of one rendition can carry;
// MaxRenditionTimedActions bounds them across all axes (the API lists at most ten).
const (
	MaxTimedActionVariants   = 4
	MaxRenditionTimedActions = 10
)

var timedActionVariantPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

var (
	ErrTimedActionNotFound = errors.New("timed action not found")
	ErrTimedActionInvalid  = errors.New("timed action request invalid")
)

type TimedActionLocation struct {
	ID             string
	LibraryID      string
	SourceID       string
	AssetID        string
	BlobID         string
	Axis           string
	BindingKeyHash string
	RelativePath   string
	Size           int64
	ModifiedAt     time.Time
	ObservedAt     time.Time
	Available      bool
	MissingAt      *time.Time
	SummaryVersion string
	// ScanRecordCurrent reports, from FindTimedActionLocations only, that the
	// location and its scan inventory row are available with the same size and
	// modification time, so observing it unchanged would rewrite nothing but
	// timestamps and the scan stamp.
	ScanRecordCurrent bool
}

type TimedActionTrack struct {
	AssetID           string
	RenditionID       string
	Axis              string
	Variant           string
	Label             string
	IsDefault         bool
	BindingOffsetMS   int64
	AssociationMethod string
	Confidence        float64
	Enabled           bool
	ParseStatus       string
	DiagnosticCode    string
	ParserVersion     string
	DetectedVersion   string
	ActionCount       int64
	FirstAtMS         int64
	LastAtMS          int64
	ByteSize          int64
	ChecksumSHA256    string
	SummaryVersion    string
	Heatmap           []int
	AverageSpeed      float64
	PeakSpeed         float64
	ActiveDurationMS  int64
}

type TimedActionContent struct {
	Track        TimedActionTrack
	SourceRoot   string
	RelativePath string
	Normalized   []byte
}

type SetTimedActionBindingParams struct {
	AssetID      string
	Axis         string
	PreviousAxis string
	Variant      string
	Label        string
	// Default makes this the axis default; nil keeps the current choice.
	Default         *bool
	BindingOffsetMS int64
	Enabled         bool
}

type TimedActionCandidate struct {
	AssetID        string    `json:"assetId"`
	Axis           string    `json:"axis"`
	DiagnosticCode string    `json:"diagnosticCode"`
	MediaStem      string    `json:"mediaStem"`
	CandidateCount int64     `json:"candidateCount"`
	ObservedAt     time.Time `json:"observedAt"`
}

func (database *Database) ListTimedActionCandidates(ctx context.Context, libraryID string) ([]TimedActionCandidate, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT asset_id,axis,diagnostic_code,media_stem,
		candidate_count,observed_at FROM timed_action_binding_candidates WHERE library_id=?
		ORDER BY observed_at DESC,id DESC LIMIT 100`), libraryID)
	if err != nil {
		return nil, fmt.Errorf("list timed-action candidates: %w", err)
	}
	defer rows.Close()
	result := make([]TimedActionCandidate, 0)
	for rows.Next() {
		var candidate TimedActionCandidate
		var observed string
		if err := rows.Scan(&candidate.AssetID, &candidate.Axis, &candidate.DiagnosticCode,
			&candidate.MediaStem, &candidate.CandidateCount, &observed); err != nil {
			return nil, fmt.Errorf("scan timed-action candidate: %w", err)
		}
		candidate.ObservedAt, err = parseTime(observed)
		if err != nil {
			return nil, fmt.Errorf("parse timed-action candidate time: %w", err)
		}
		result = append(result, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate timed-action candidates: %w", err)
	}
	return result, nil
}

func (database *Database) FindTimedActionLocations(ctx context.Context, libraryID string,
	lookups []FileLocationLookup) ([]TimedActionLocation, error) {
	if len(lookups) == 0 {
		return []TimedActionLocation{}, nil
	}
	if len(lookups) > 500 {
		return nil, ErrTimedActionInvalid
	}
	conditions := make([]string, 0, len(lookups))
	arguments := make([]any, 0, len(lookups)*2+1)
	arguments = append(arguments, libraryID)
	for _, lookup := range lookups {
		conditions = append(conditions, "(source_id = ? AND path_hash = ?)")
		arguments = append(arguments, lookup.SourceID, hashLocator(lookup.RelativePath))
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT tal.id,tal.library_id,tal.source_id,tal.asset_id,
		taa.blob_id,tal.axis,tal.binding_key_hash,tal.relative_path,tal.size_bytes,tal.modified_at,tal.observed_at,
		tal.available,tal.missing_at,taa.summary_version,
		(tal.missing_at IS NULL AND EXISTS (SELECT 1 FROM scan_inventory_entries si
			WHERE si.source_id = tal.source_id AND si.path_hash = tal.path_hash AND si.library_id = tal.library_id
			AND si.relative_path = tal.relative_path AND si.available = TRUE AND si.missing_at IS NULL
			AND si.size_bytes = tal.size_bytes AND si.modified_at = tal.modified_at))
		FROM timed_action_locations tal JOIN timed_action_assets taa ON taa.id=tal.asset_id
		WHERE tal.library_id = ? AND (`+strings.Join(conditions, " OR ")+`)`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("find timed-action locations: %w", err)
	}
	defer rows.Close()
	result := make([]TimedActionLocation, 0, len(lookups))
	for rows.Next() {
		var recordCurrent bool
		location, scanErr := scanTimedActionLocation(rows, &recordCurrent)
		if scanErr != nil {
			return nil, scanErr
		}
		location.ScanRecordCurrent = recordCurrent && location.Available
		result = append(result, location)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate timed-action locations: %w", err)
	}
	return result, nil
}

func (database *Database) commitObservedTimedAction(ctx context.Context, tx *sql.Tx, file ObservedFile) error {
	observed := file.TimedAction
	if observed == nil || !validTimedActionAxis(observed.Axis) || len(file.SHA256) != 64 || file.Size < 0 {
		if observed == nil || !validTimedActionAxis(observed.Axis) || file.LocationID == "" || file.BlobID == "" {
			return ErrTimedActionInvalid
		}
	}
	heatmapJSON := observed.HeatmapJSON
	if strings.TrimSpace(heatmapJSON) == "" {
		heatmapJSON = "[]"
	}
	mediaStem, _, ok := timedactions.AxisForSidecar(file.RelativePath)
	if !ok {
		return ErrTimedActionInvalid
	}
	bindingKey := timedActionBindingKey(filepath.ToSlash(filepath.Dir(file.RelativePath)), mediaStem)
	if file.LocationID != "" && file.BlobID != "" && file.SHA256 == "" {
		result, err := tx.ExecContext(ctx, database.bind(`UPDATE timed_action_locations SET observed_at=?,
			last_scan_id=?,available=?,missing_at=NULL,updated_at=? WHERE id=? AND library_id=? AND source_id=?
			AND asset_id IN (SELECT id FROM timed_action_assets WHERE blob_id=?)`), formatTime(file.ObservedAt),
			file.ScanID, true, formatTime(file.ObservedAt), file.LocationID, file.LibraryID, file.SourceID, file.BlobID)
		if err != nil {
			return fmt.Errorf("refresh unchanged timed-action location: %w", err)
		}
		return requireChangedFileLocation(result)
	}

	blobID, err := database.upsertTimedActionBlobTx(ctx, tx, file.SHA256, file.Size, file.ObservedAt)
	if err != nil {
		return err
	}
	assetID := ""
	err = tx.QueryRowContext(ctx, database.bind(`SELECT id FROM timed_action_assets WHERE blob_id=?`), blobID).Scan(&assetID)
	if errors.Is(err, sql.ErrNoRows) {
		assetID, err = newUUIDv7()
		if err != nil {
			return fmt.Errorf("create timed-action asset identifier: %w", err)
		}
		_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO timed_action_assets
			(id,blob_id,format,detected_version,byte_size,action_count,first_at_ms,last_at_ms,position_min,
			position_max,parse_status,diagnostic_code,parser_version,normalized_actions_json,summary_version,
			heatmap_json,average_speed,peak_speed,active_duration_ms,created_at,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`), assetID, blobID, "funscript", observed.DetectedVersion,
			file.Size, observed.ActionCount, observed.FirstAtMS, observed.LastAtMS, observed.PositionMin,
			observed.PositionMax, observed.ParseStatus, observed.DiagnosticCode, observed.ParserVersion,
			observed.NormalizedActionsJSON, observed.SummaryVersion, heatmapJSON, observed.AverageSpeed,
			observed.PeakSpeed, observed.ActiveDurationMS, formatTime(file.ObservedAt), formatTime(file.ObservedAt))
	} else if err == nil {
		_, err = tx.ExecContext(ctx, database.bind(`UPDATE timed_action_assets SET detected_version=?,byte_size=?,
			action_count=?,first_at_ms=?,last_at_ms=?,position_min=?,position_max=?,parse_status=?,diagnostic_code=?,
			parser_version=?,normalized_actions_json=?,summary_version=?,heatmap_json=?,average_speed=?,peak_speed=?,
			active_duration_ms=?,updated_at=? WHERE id=?`), observed.DetectedVersion, file.Size,
			observed.ActionCount, observed.FirstAtMS, observed.LastAtMS, observed.PositionMin, observed.PositionMax,
			observed.ParseStatus, observed.DiagnosticCode, observed.ParserVersion, observed.NormalizedActionsJSON,
			observed.SummaryVersion, heatmapJSON, observed.AverageSpeed, observed.PeakSpeed,
			observed.ActiveDurationMS, formatTime(file.ObservedAt), assetID)
	}
	if err != nil {
		return fmt.Errorf("persist timed-action asset: %w", err)
	}

	pathHash := hashLocator(file.RelativePath)
	locationID := ""
	err = tx.QueryRowContext(ctx, database.bind(`SELECT id FROM timed_action_locations
		WHERE source_id=? AND path_hash=?`), file.SourceID, pathHash).Scan(&locationID)
	if errors.Is(err, sql.ErrNoRows) {
		locationID, err = newUUIDv7()
		if err != nil {
			return fmt.Errorf("create timed-action location identifier: %w", err)
		}
		_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO timed_action_locations
			(id,library_id,source_id,asset_id,axis,binding_key_hash,relative_path,path_hash,size_bytes,modified_at,
			observed_at,last_scan_id,available,missing_at,created_at,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,NULL,?,?)`), locationID, file.LibraryID, file.SourceID, assetID,
			observed.Axis, bindingKey, file.RelativePath, pathHash, file.Size, formatTime(file.ModifiedAt),
			formatTime(file.ObservedAt), file.ScanID, true, formatTime(file.ObservedAt), formatTime(file.ObservedAt))
	} else if err == nil {
		_, err = tx.ExecContext(ctx, database.bind(`UPDATE timed_action_locations SET asset_id=?,axis=?,
			binding_key_hash=?,relative_path=?,size_bytes=?,modified_at=?,observed_at=?,last_scan_id=?,available=?,
			missing_at=NULL,updated_at=? WHERE id=?`), assetID, observed.Axis, bindingKey, file.RelativePath, file.Size,
			formatTime(file.ModifiedAt), formatTime(file.ObservedAt), file.ScanID, true, formatTime(file.ObservedAt),
			locationID)
	}
	if err != nil {
		return fmt.Errorf("persist timed-action location: %w", err)
	}
	return database.reconcileTimedActionBindingKeyTx(ctx, tx, file.LibraryID, file.SourceID, bindingKey,
		file.ObservedAt)
}

func (database *Database) upsertTimedActionBlobTx(ctx context.Context, tx *sql.Tx, digest string, size int64,
	now time.Time) (string, error) {
	candidate, err := newUUIDv7()
	if err != nil {
		return "", fmt.Errorf("create timed-action blob identifier: %w", err)
	}
	statement := `INSERT INTO media_blobs (id,sha256,size_bytes,created_at) VALUES (?,?,?,?)
		ON CONFLICT (sha256) DO NOTHING`
	if _, err := tx.ExecContext(ctx, database.bind(statement), candidate, digest, size, formatTime(now)); err != nil {
		return "", fmt.Errorf("insert timed-action blob: %w", err)
	}
	var id string
	var storedSize int64
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT id,size_bytes FROM media_blobs WHERE sha256=?`),
		digest).Scan(&id, &storedSize); err != nil {
		return "", fmt.Errorf("resolve timed-action blob: %w", err)
	}
	if storedSize != size {
		return "", errors.New("resolve timed-action blob: digest size mismatch")
	}
	return id, nil
}

func (database *Database) reconcileTimedActionsForMediaLocationTx(ctx context.Context, tx *sql.Tx,
	location catalogLocation, now time.Time) error {
	bindingKey := timedActionBindingKey(filepath.ToSlash(filepath.Dir(location.RelativePath)),
		strings.TrimSuffix(filepath.Base(location.RelativePath), filepath.Ext(location.RelativePath)))
	return database.reconcileTimedActionBindingKeyTx(ctx, tx, location.LibraryID, location.SourceID, bindingKey, now)
}

func (database *Database) reconcileTimedActionBindingKeyTx(ctx context.Context, tx *sql.Tx, libraryID,
	sourceID, bindingKey string, now time.Time) error {
	scriptRows, err := tx.QueryContext(ctx, database.bind(`SELECT tal.asset_id,tal.axis,taa.parse_status
		FROM timed_action_locations tal JOIN timed_action_assets taa ON taa.id=tal.asset_id
		WHERE tal.library_id=? AND tal.source_id=? AND tal.binding_key_hash=? AND tal.available=?
		ORDER BY tal.axis,tal.id LIMIT ?`), libraryID, sourceID, bindingKey, true, maxTimedActionCandidates+1)
	if err != nil {
		return fmt.Errorf("list timed-action binding candidates: %w", err)
	}
	type scriptCandidate struct{ assetID, axis, status string }
	scripts := make([]scriptCandidate, 0)
	for scriptRows.Next() {
		var item scriptCandidate
		if err := scriptRows.Scan(&item.assetID, &item.axis, &item.status); err != nil {
			_ = scriptRows.Close()
			return fmt.Errorf("scan timed-action binding candidate: %w", err)
		}
		scripts = append(scripts, item)
	}
	if err := scriptRows.Err(); err != nil {
		_ = scriptRows.Close()
		return fmt.Errorf("iterate timed-action binding candidates: %w", err)
	}
	_ = scriptRows.Close()
	if len(scripts) == 0 {
		return nil
	}
	mediaRows, err := tx.QueryContext(ctx, database.bind(`SELECT sr.rendition_id,fl.relative_path
		FROM file_locations fl JOIN scanner_renditions sr ON sr.library_id=fl.library_id AND sr.blob_id=fl.blob_id
		WHERE fl.library_id=? AND fl.source_id=? AND fl.timed_action_binding_key_hash=? AND fl.available=?
		ORDER BY fl.id LIMIT ?`), libraryID, sourceID, bindingKey, true, maxTimedActionCandidates+1)
	if err != nil {
		return fmt.Errorf("list media candidates for timed actions: %w", err)
	}
	// The binding key is intentionally recomputed from path in Go so SQL never interprets path metacharacters.
	renditions := make([]string, 0, 2)
	seenRenditions := make(map[string]struct{})
	for mediaRows.Next() {
		var renditionID, relativePath string
		if err := mediaRows.Scan(&renditionID, &relativePath); err != nil {
			_ = mediaRows.Close()
			return fmt.Errorf("scan media candidate for timed actions: %w", err)
		}
		key := timedActionBindingKey(filepath.ToSlash(filepath.Dir(relativePath)),
			strings.TrimSuffix(filepath.Base(relativePath), filepath.Ext(relativePath)))
		if key == bindingKey {
			if _, duplicate := seenRenditions[renditionID]; duplicate {
				continue
			}
			seenRenditions[renditionID] = struct{}{}
			renditions = append(renditions, renditionID)
			if len(renditions) > 1 {
				break
			}
		}
	}
	if err := mediaRows.Err(); err != nil {
		_ = mediaRows.Close()
		return fmt.Errorf("iterate media candidates for timed actions: %w", err)
	}
	_ = mediaRows.Close()
	// Take the lock manual binds take, so the variant counts below see their writes.
	if len(renditions) == 1 {
		if _, err := tx.ExecContext(ctx, database.bind(`SELECT id FROM renditions WHERE id=? FOR UPDATE`),
			renditions[0]); err != nil {
			return fmt.Errorf("lock timed-action rendition: %w", err)
		}
	}
	for _, script := range scripts {
		if len(renditions) != 1 || script.status != string(timedactions.StatusPlayable) {
			if err := database.recordTimedActionCandidateTx(ctx, tx, libraryID, sourceID, script.assetID,
				script.axis, bindingKey, int64(len(renditions)), now); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM timed_action_binding_candidates
			WHERE source_id=? AND asset_id=? AND axis=?`), sourceID, script.assetID, script.axis); err != nil {
			return fmt.Errorf("clear resolved timed-action candidate: %w", err)
		}
		var existingMethod string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT association_method
			FROM media_timed_action_bindings WHERE rendition_id=? AND axis=? AND variant=''`), renditions[0],
			script.axis).Scan(&existingMethod)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("inspect existing timed-action authority: %w", err)
		}
		if existingMethod == "manual" {
			continue
		}
		// Authority may have changed since the read; enforce it on the conflicting row.
		// A sidecar is the default only when no labeled variant already is.
		statement := `INSERT INTO media_timed_action_bindings
			(rendition_id,asset_id,axis,binding_offset_ms,association_method,confidence,enabled,created_at,updated_at,
			variant,label,is_default)
			SELECT ?,?,?,?,?,?,?,?,?,'','',NOT EXISTS (SELECT 1 FROM media_timed_action_bindings d
				WHERE d.rendition_id=? AND d.axis=? AND d.is_default)
			WHERE ((SELECT COUNT(*) FROM media_timed_action_bindings c WHERE c.rendition_id=?) < ?
				AND (SELECT COUNT(*) FROM media_timed_action_bindings c
					WHERE c.rendition_id=? AND c.axis=?) < ?)
				OR EXISTS (SELECT 1 FROM media_timed_action_bindings c
					WHERE c.rendition_id=? AND c.axis=? AND c.variant='')
			ON CONFLICT (rendition_id,axis,variant) DO UPDATE SET
			asset_id=excluded.asset_id,association_method=excluded.association_method,confidence=excluded.confidence,
			enabled=excluded.enabled,updated_at=excluded.updated_at
			WHERE media_timed_action_bindings.association_method <> 'manual'`
		if _, err := tx.ExecContext(ctx, database.bind(statement), renditions[0], script.assetID, script.axis,
			0, "sidecar", 1.0, true, formatTime(now), formatTime(now), renditions[0], script.axis,
			renditions[0], MaxRenditionTimedActions, renditions[0], script.axis, MaxTimedActionVariants,
			renditions[0], script.axis); err != nil {
			return fmt.Errorf("bind timed-action sidecar: %w", err)
		}
	}
	return nil
}

func (database *Database) recordTimedActionCandidateTx(ctx context.Context, tx *sql.Tx, libraryID,
	sourceID, assetID, axis, bindingKey string, count int64, now time.Time) error {
	diagnostic := "media_missing"
	if count > 1 {
		diagnostic = "media_ambiguous"
	}
	id, err := newUUIDv7()
	if err != nil {
		return fmt.Errorf("create timed-action candidate identifier: %w", err)
	}
	statement := `INSERT INTO timed_action_binding_candidates
		(id,library_id,source_id,asset_id,axis,media_stem,candidate_count,diagnostic_code,observed_at)
		VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT (source_id,asset_id,axis) DO UPDATE SET
		candidate_count=excluded.candidate_count,diagnostic_code=excluded.diagnostic_code,observed_at=excluded.observed_at`
	if _, err := tx.ExecContext(ctx, database.bind(statement), id, libraryID, sourceID, assetID, axis,
		bindingKey, count, diagnostic, formatTime(now)); err != nil {
		return fmt.Errorf("record timed-action binding diagnostic: %w", err)
	}
	return nil
}

func (database *Database) ListRenditionTimedActions(ctx context.Context, libraryID,
	renditionID string) ([]TimedActionTrack, error) {
	result, err := database.ListRenditionsTimedActions(ctx, libraryID, []string{renditionID})
	return result[renditionID], err
}

func (database *Database) ListRenditionsTimedActions(ctx context.Context, libraryID string,
	renditionIDs []string) (map[string][]TimedActionTrack, error) {
	result := make(map[string][]TimedActionTrack, len(renditionIDs))
	if len(renditionIDs) == 0 {
		return result, nil
	}
	if len(renditionIDs) > 500 {
		return nil, ErrTimedActionInvalid
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(renditionIDs)), ",")
	arguments := make([]any, 0, len(renditionIDs)+1)
	arguments = append(arguments, libraryID)
	for _, renditionID := range renditionIDs {
		arguments = append(arguments, renditionID)
		result[renditionID] = []TimedActionTrack{}
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT taa.id,b.rendition_id,b.axis,
		b.variant,b.label,b.is_default,b.binding_offset_ms,b.association_method,b.confidence,b.enabled,taa.parse_status,
		CASE WHEN r.duration_ms > 0 AND taa.last_at_ms > r.duration_ms THEN 'timeline_out_of_range'
		ELSE taa.diagnostic_code END,
		taa.parser_version,taa.detected_version,taa.action_count,taa.first_at_ms,taa.last_at_ms,taa.byte_size,mb.sha256,
		taa.summary_version,taa.heatmap_json,taa.average_speed,taa.peak_speed,taa.active_duration_ms
		FROM media_timed_action_bindings b JOIN timed_action_assets taa ON taa.id=b.asset_id
		JOIN media_blobs mb ON mb.id=taa.blob_id JOIN renditions r ON r.id=b.rendition_id
		JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id
		JOIN scenes s ON s.id=e.scene_id WHERE s.library_id=? AND b.rendition_id IN (`+placeholders+`)
		ORDER BY b.rendition_id,b.axis,b.is_default DESC,b.variant`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("list rendition timed actions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var track TimedActionTrack
		var heatmapJSON string
		if err := rows.Scan(&track.AssetID, &track.RenditionID, &track.Axis, &track.Variant, &track.Label,
			&track.IsDefault, &track.BindingOffsetMS,
			&track.AssociationMethod, &track.Confidence, &track.Enabled, &track.ParseStatus,
			&track.DiagnosticCode, &track.ParserVersion, &track.DetectedVersion, &track.ActionCount,
			&track.FirstAtMS, &track.LastAtMS, &track.ByteSize, &track.ChecksumSHA256,
			&track.SummaryVersion, &heatmapJSON, &track.AverageSpeed, &track.PeakSpeed,
			&track.ActiveDurationMS); err != nil {
			return nil, fmt.Errorf("scan rendition timed action: %w", err)
		}
		if err := json.Unmarshal([]byte(heatmapJSON), &track.Heatmap); err != nil || len(track.Heatmap) > timedactions.SummaryBuckets {
			return nil, fmt.Errorf("decode timed-action heatmap: invalid stored summary")
		}
		result[track.RenditionID] = append(result[track.RenditionID], track)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rendition timed actions: %w", err)
	}
	return result, nil
}

func (database *Database) ResolveTimedActionContent(ctx context.Context, libraryID, renditionID,
	assetID string) (TimedActionContent, error) {
	var content TimedActionContent
	var modifiedAt, observedAt string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT taa.id,b.rendition_id,b.axis,
		b.binding_offset_ms,b.association_method,b.confidence,b.enabled,taa.parse_status,taa.diagnostic_code,
		taa.parser_version,taa.detected_version,taa.action_count,taa.first_at_ms,taa.last_at_ms,taa.byte_size,
		mb.sha256,ls.locator,tal.relative_path,taa.normalized_actions_json,tal.modified_at,tal.observed_at
		FROM media_timed_action_bindings b JOIN timed_action_assets taa ON taa.id=b.asset_id
		JOIN media_blobs mb ON mb.id=taa.blob_id JOIN timed_action_locations tal ON tal.asset_id=taa.id
		JOIN library_sources ls ON ls.id=tal.source_id JOIN renditions r ON r.id=b.rendition_id
		JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id
		JOIN scenes s ON s.id=e.scene_id WHERE s.library_id=? AND b.rendition_id=? AND taa.id=?
		AND b.enabled=? AND tal.available=? AND ls.enabled=? ORDER BY tal.id LIMIT 1`), libraryID, renditionID,
		assetID, true, true, true).Scan(&content.Track.AssetID, &content.Track.RenditionID, &content.Track.Axis,
		&content.Track.BindingOffsetMS, &content.Track.AssociationMethod, &content.Track.Confidence,
		&content.Track.Enabled, &content.Track.ParseStatus, &content.Track.DiagnosticCode,
		&content.Track.ParserVersion, &content.Track.DetectedVersion, &content.Track.ActionCount,
		&content.Track.FirstAtMS, &content.Track.LastAtMS, &content.Track.ByteSize,
		&content.Track.ChecksumSHA256, &content.SourceRoot, &content.RelativePath, &content.Normalized,
		&modifiedAt, &observedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TimedActionContent{}, ErrTimedActionNotFound
	}
	if err != nil {
		return TimedActionContent{}, fmt.Errorf("resolve timed-action content: %w", err)
	}
	return content, nil
}

func (database *Database) SetTimedActionBinding(ctx context.Context, libraryID, renditionID string,
	params SetTimedActionBindingParams) (TimedActionTrack, error) {
	params.Label = strings.TrimSpace(params.Label)
	if !validTimedActionAxis(params.Axis) || (params.PreviousAxis != "" && !validTimedActionAxis(params.PreviousAxis)) ||
		strings.TrimSpace(params.AssetID) == "" || !validTimedActionVariant(params.Variant) ||
		!validTimedActionLabel(params.Label) ||
		params.BindingOffsetMS < -86_400_000 || params.BindingOffsetMS > 86_400_000 {
		return TimedActionTrack{}, ErrTimedActionInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return TimedActionTrack{}, fmt.Errorf("begin timed-action binding: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var valid int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM renditions r
		JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id
		JOIN scenes s ON s.id=e.scene_id JOIN timed_action_assets taa ON taa.id=?
		WHERE r.id=? AND s.library_id=? AND taa.parse_status='playable' AND EXISTS (
			SELECT 1 FROM timed_action_locations tal WHERE tal.asset_id=taa.id AND tal.library_id=? AND tal.available=?)`),
		params.AssetID, renditionID, libraryID, libraryID, true).Scan(&valid); err != nil {
		return TimedActionTrack{}, fmt.Errorf("validate timed-action binding: %w", err)
	}
	if valid != 1 {
		return TimedActionTrack{}, ErrTimedActionNotFound
	}
	// Serialize writers on this rendition so the variant limit and the default hold.
	if _, err := tx.ExecContext(ctx, database.bind(`SELECT id FROM renditions WHERE id=? FOR UPDATE`),
		renditionID); err != nil {
		return TimedActionTrack{}, fmt.Errorf("lock timed-action rendition: %w", err)
	}
	now := time.Now().UTC()
	if params.PreviousAxis != "" && params.PreviousAxis != params.Axis {
		result, deleteErr := tx.ExecContext(ctx, database.bind(`DELETE FROM media_timed_action_bindings
			WHERE rendition_id=? AND axis=? AND variant=? AND EXISTS (SELECT 1 FROM renditions r
			JOIN presentations p ON p.id=r.presentation_id JOIN editions e ON e.id=p.edition_id
			JOIN scenes s ON s.id=e.scene_id WHERE r.id=media_timed_action_bindings.rendition_id
			AND s.library_id=?)`), renditionID, params.PreviousAxis, params.Variant, libraryID)
		if deleteErr != nil {
			return TimedActionTrack{}, fmt.Errorf("replace timed-action binding axis: %w", deleteErr)
		}
		changed, deleteErr := result.RowsAffected()
		if deleteErr != nil {
			return TimedActionTrack{}, fmt.Errorf("count replaced timed-action binding axis: %w", deleteErr)
		}
		if changed != 1 {
			return TimedActionTrack{}, ErrTimedActionNotFound
		}
		if err := database.ensureTimedActionDefaultTx(ctx, tx, renditionID, params.PreviousAxis); err != nil {
			return TimedActionTrack{}, err
		}
	}
	var others, existing, total int
	var existingDefault bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT
		COUNT(*) FILTER (WHERE axis=? AND variant<>?), COUNT(*) FILTER (WHERE axis=? AND variant=?),
		COALESCE(BOOL_OR(is_default) FILTER (WHERE axis=? AND variant=?),FALSE), COUNT(*)
		FROM media_timed_action_bindings WHERE rendition_id=?`), params.Axis, params.Variant, params.Axis,
		params.Variant, params.Axis, params.Variant, renditionID).Scan(&others, &existing, &existingDefault,
		&total); err != nil {
		return TimedActionTrack{}, fmt.Errorf("count timed-action variants: %w", err)
	}
	if existing == 0 && (others >= MaxTimedActionVariants || total >= MaxRenditionTimedActions) {
		return TimedActionTrack{}, ErrTimedActionInvalid
	}
	isDefault := existingDefault
	if params.Default != nil {
		isDefault = *params.Default
	}
	if isDefault {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE media_timed_action_bindings SET is_default=FALSE
			WHERE rendition_id=? AND axis=? AND variant<>? AND is_default`), renditionID, params.Axis,
			params.Variant); err != nil {
			return TimedActionTrack{}, fmt.Errorf("clear timed-action default: %w", err)
		}
	}
	statement := `INSERT INTO media_timed_action_bindings
		(rendition_id,asset_id,axis,variant,label,is_default,binding_offset_ms,association_method,confidence,enabled,
		created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT (rendition_id,axis,variant) DO UPDATE SET
		asset_id=excluded.asset_id,label=excluded.label,is_default=excluded.is_default,
		binding_offset_ms=excluded.binding_offset_ms,association_method=excluded.association_method,
		confidence=excluded.confidence,enabled=excluded.enabled,updated_at=excluded.updated_at`
	if _, err := tx.ExecContext(ctx, database.bind(statement), renditionID, params.AssetID, params.Axis,
		params.Variant, params.Label, isDefault, params.BindingOffsetMS, "manual", 1.0, params.Enabled,
		formatTime(now), formatTime(now)); err != nil {
		return TimedActionTrack{}, fmt.Errorf("persist timed-action binding: %w", err)
	}
	if err := database.ensureTimedActionDefaultTx(ctx, tx, renditionID, params.Axis); err != nil {
		return TimedActionTrack{}, err
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.timed_action",
		json.RawMessage(`{"operation":"bind"}`)); err != nil {
		return TimedActionTrack{}, err
	}
	if err := tx.Commit(); err != nil {
		return TimedActionTrack{}, fmt.Errorf("commit timed-action binding: %w", err)
	}
	tracks, err := database.ListRenditionTimedActions(ctx, libraryID, renditionID)
	if err != nil {
		return TimedActionTrack{}, err
	}
	for _, track := range tracks {
		if track.Axis == params.Axis && track.Variant == params.Variant && track.AssetID == params.AssetID {
			return track, nil
		}
	}
	return TimedActionTrack{}, ErrTimedActionNotFound
}

// ensureTimedActionDefaultTx makes the first variant the default when an axis has none.
func (database *Database) ensureTimedActionDefaultTx(ctx context.Context, tx *sql.Tx, renditionID, axis string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE media_timed_action_bindings SET is_default=TRUE
		WHERE rendition_id=? AND axis=? AND variant=(SELECT MIN(variant) FROM media_timed_action_bindings
			WHERE rendition_id=? AND axis=?)
		AND NOT EXISTS (SELECT 1 FROM media_timed_action_bindings d WHERE d.rendition_id=? AND d.axis=? AND d.is_default)`),
		renditionID, axis, renditionID, axis, renditionID, axis); err != nil {
		return fmt.Errorf("choose timed-action default: %w", err)
	}
	return nil
}

// DeleteTimedActionBinding removes one variant, or every variant of the axis when variant is nil.
func (database *Database) DeleteTimedActionBinding(ctx context.Context, libraryID, renditionID,
	axis string, variant *string) error {
	if !validTimedActionAxis(axis) || (variant != nil && !validTimedActionVariant(*variant)) {
		return ErrTimedActionInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin timed-action unbind: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := `DELETE FROM media_timed_action_bindings WHERE rendition_id=?
		AND axis=? AND EXISTS (SELECT 1 FROM renditions r JOIN presentations p ON p.id=r.presentation_id
		JOIN editions e ON e.id=p.edition_id JOIN scenes s ON s.id=e.scene_id
		WHERE r.id=media_timed_action_bindings.rendition_id AND s.library_id=?)`
	arguments := []any{renditionID, axis, libraryID}
	if variant != nil {
		query += ` AND variant=?`
		arguments = append(arguments, *variant)
	}
	result, err := tx.ExecContext(ctx, database.bind(query), arguments...)
	if err != nil {
		return fmt.Errorf("delete timed-action binding: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count timed-action unbind: %w", err)
	}
	if changed < 1 {
		return ErrTimedActionNotFound
	}
	if err := database.ensureTimedActionDefaultTx(ctx, tx, renditionID, axis); err != nil {
		return err
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.timed_action",
		json.RawMessage(`{"operation":"unbind"}`)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit timed-action unbind: %w", err)
	}
	return nil
}

func validTimedActionVariant(value string) bool {
	return value == "" || timedActionVariantPattern.MatchString(value)
}

func validTimedActionLabel(value string) bool {
	if len(value) > 64 {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func timedActionBindingKey(directory, stem string) string {
	normalized := strings.ToLower(filepath.ToSlash(filepath.Clean(directory)) + "\x00" + strings.TrimSpace(stem))
	digest := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(digest[:])
}

func timedActionMediaBindingKey(relativePath string) string {
	return timedActionBindingKey(filepath.ToSlash(filepath.Dir(relativePath)),
		strings.TrimSuffix(filepath.Base(relativePath), filepath.Ext(relativePath)))
}

func validTimedActionAxis(value string) bool {
	switch timedactions.Axis(value) {
	case timedactions.AxisStroke, timedactions.AxisSurge, timedactions.AxisSway, timedactions.AxisTwist,
		timedactions.AxisRoll, timedactions.AxisPitch, timedactions.AxisVibrate, timedactions.AxisValve,
		timedactions.AxisSuction, timedactions.AxisLubricate:
		return true
	default:
		return false
	}
}

func scanTimedActionLocation(row rowScanner, extra ...any) (TimedActionLocation, error) {
	var location TimedActionLocation
	var modifiedAt, observedAt string
	var missingAt sql.NullString
	destinations := append([]any{&location.ID, &location.LibraryID, &location.SourceID, &location.AssetID,
		&location.BlobID, &location.Axis, &location.BindingKeyHash, &location.RelativePath, &location.Size, &modifiedAt,
		&observedAt, &location.Available, &missingAt, &location.SummaryVersion}, extra...)
	if err := row.Scan(destinations...); err != nil {
		return TimedActionLocation{}, fmt.Errorf("scan timed-action location: %w", err)
	}
	var err error
	if location.ModifiedAt, err = parseTime(modifiedAt); err != nil {
		return TimedActionLocation{}, err
	}
	if location.ObservedAt, err = parseTime(observedAt); err != nil {
		return TimedActionLocation{}, err
	}
	if missingAt.Valid {
		parsed, parseErr := parseTime(missingAt.String)
		if parseErr != nil {
			return TimedActionLocation{}, parseErr
		}
		location.MissingAt = &parsed
	}
	return location, nil
}

func normalizedActionsJSON(actions []timedactions.Action) string {
	payload, _ := json.Marshal(actions)
	return string(payload)
}
