package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrFileLifecycleNotFound = errors.New("file lifecycle target not found")

type FileLifecycleTarget struct {
	Source   LibrarySource
	Location FileLocation
}
type FileLifecycleOperation struct {
	ID, LibraryID, SourceID, LocationID, Action, Status                     string
	FromRelativePath, ToRelativePath, BlobID, ActorSubjectDigest, ErrorCode string
	ExpectedSize                                                            int64
	ExpectedModifiedAt, CreatedAt, UpdatedAt                                time.Time
}

func (database *Database) GetFileLifecycleTarget(ctx context.Context, libraryID, locationID string) (FileLifecycleTarget, error) {
	location, err := scanFileLocation(database.sql.QueryRowContext(ctx, database.bind(`SELECT `+fileLocationProjection+` FROM file_locations fl
		LEFT JOIN media_inspections mi ON mi.blob_id=fl.blob_id WHERE fl.library_id=? AND fl.id=?`), strings.TrimSpace(libraryID), strings.TrimSpace(locationID)))
	if errors.Is(err, sql.ErrNoRows) {
		return FileLifecycleTarget{}, ErrFileLifecycleNotFound
	}
	if err != nil {
		return FileLifecycleTarget{}, fmt.Errorf("get file lifecycle location: %w", err)
	}
	source, err := database.GetLibrarySource(ctx, location.SourceID)
	if err != nil {
		return FileLifecycleTarget{}, err
	}
	if source.LibraryID != libraryID {
		return FileLifecycleTarget{}, ErrFileLifecycleNotFound
	}
	return FileLifecycleTarget{Source: source, Location: location}, nil
}

func (database *Database) BeginFileLifecycleOperation(ctx context.Context, target FileLifecycleTarget, action, toPath, actor string) (FileLifecycleOperation, error) {
	id, err := newUUIDv7()
	if err != nil {
		return FileLifecycleOperation{}, err
	}
	now := time.Now().UTC()
	operation := FileLifecycleOperation{ID: id, LibraryID: target.Location.LibraryID, SourceID: target.Source.ID, LocationID: target.Location.ID, Action: action, Status: "running", FromRelativePath: target.Location.RelativePath, ToRelativePath: toPath, BlobID: target.Location.BlobID, ExpectedSize: target.Location.Size, ExpectedModifiedAt: target.Location.ModifiedAt, ActorSubjectDigest: actor, CreatedAt: now, UpdatedAt: now}
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO file_lifecycle_operations
		(id,library_id,source_id,location_id,action,status,from_relative_path,to_relative_path,expected_blob_id,expected_size_bytes,expected_modified_at,actor_subject_digest,error_code,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`), operation.ID, operation.LibraryID, operation.SourceID, operation.LocationID, operation.Action, operation.Status, operation.FromRelativePath, operation.ToRelativePath, operation.BlobID, operation.ExpectedSize, formatTime(operation.ExpectedModifiedAt), operation.ActorSubjectDigest, "", formatTime(now), formatTime(now))
	if err != nil {
		return FileLifecycleOperation{}, fmt.Errorf("begin file lifecycle operation: %w", err)
	}
	return operation, nil
}

func (database *Database) CompleteFileLifecycleMove(ctx context.Context, operationID, relativePath string, available bool) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var missing any = nil
	if !available {
		missing = formatTime(now)
	}
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE file_locations SET relative_path=?,path_hash=?,available=?,missing_at=?,updated_at=?
		WHERE id=(SELECT location_id FROM file_lifecycle_operations WHERE id=? AND status='running')`), relativePath, hashLocator(relativePath), available, missing, formatTime(now), operationID)
	if err != nil {
		return fmt.Errorf("update lifecycle location: %w", err)
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return ErrFileLifecycleNotFound
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE file_lifecycle_operations SET to_relative_path=? WHERE id=?`), relativePath, operationID); err != nil {
		return err
	}
	if err := finishLifecycleOperationTx(ctx, database, tx, operationID, "completed", ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (database *Database) CompleteFileLifecycleDelete(ctx context.Context, operationID string) error {
	return database.finishLifecycleWithAvailability(ctx, operationID, false, "completed", "")
}
func (database *Database) PrepareFileLifecycleDelete(ctx context.Context, operationID string) error {
	now := time.Now().UTC()
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE file_locations SET available=FALSE,missing_at=?,updated_at=?
		WHERE id=(SELECT location_id FROM file_lifecycle_operations WHERE id=? AND status='running')`), formatTime(now), formatTime(now), operationID)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return ErrFileLifecycleNotFound
	}
	return nil
}
func (database *Database) FinishFileLifecycleOperation(ctx context.Context, operationID, status, code string) error {
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE file_lifecycle_operations SET status=?,error_code=?,updated_at=? WHERE id=? AND status='running'`), status, code, formatTime(time.Now().UTC()), operationID)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return ErrFileLifecycleNotFound
	}
	return nil
}
func (database *Database) FailFileLifecycleOperation(ctx context.Context, operationID, code string, restoreAvailable bool) error {
	if err := database.finishLifecycleWithAvailability(ctx, operationID, restoreAvailable, "failed", code); err != nil {
		return err
	}
	if restoreAvailable {
		// The file is available again: what waited for a copy of it runs
		// again now; what this misses, the source wait sweep queues.
		database.resumeLocationWaits(ctx, operationID)
	}
	return nil
}

// resumeLocationWaits queues again, each in its own transaction with the
// sweep's locks and checks, the generated assets waiting for a copy of the
// file a lifecycle operation touched.
func (database *Database) resumeLocationWaits(ctx context.Context, operationID string) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT ga.id FROM generated_assets ga
		WHERE `+sourceWaitSQL+` AND ga.blob_id = (SELECT fl.blob_id FROM file_locations fl
			WHERE fl.id = (SELECT location_id FROM file_lifecycle_operations WHERE id = ?))
		ORDER BY ga.id LIMIT 1000`), operationID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	for _, id := range ids {
		if _, err := database.requeueSourceWait(ctx, id); err != nil {
			return
		}
	}
}
func (database *Database) finishLifecycleWithAvailability(ctx context.Context, operationID string, available bool, status, code string) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var missing any = nil
	if !available {
		missing = formatTime(now)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE file_locations SET available=?,missing_at=?,updated_at=? WHERE id=(SELECT location_id FROM file_lifecycle_operations WHERE id=?)`), available, missing, formatTime(now), operationID); err != nil {
		return err
	}
	if err := finishLifecycleOperationTx(ctx, database, tx, operationID, status, code); err != nil {
		return err
	}
	return tx.Commit()
}
func finishLifecycleOperationTx(ctx context.Context, database *Database, tx *sql.Tx, id, status, code string) error {
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE file_lifecycle_operations SET status=?,error_code=?,updated_at=? WHERE id=? AND status='running'`), status, code, formatTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("finish lifecycle operation: %w", err)
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return ErrFileLifecycleNotFound
	}
	return nil
}

func (database *Database) LatestCompletedTrash(ctx context.Context, libraryID, locationID string) (FileLifecycleOperation, error) {
	row := database.sql.QueryRowContext(ctx, database.bind(`SELECT id,library_id,source_id,location_id,action,status,from_relative_path,to_relative_path,expected_blob_id,expected_size_bytes,expected_modified_at,actor_subject_digest,error_code,created_at,updated_at
		FROM file_lifecycle_operations WHERE library_id=? AND location_id=? AND action='trash' AND status='completed' ORDER BY created_at DESC,id DESC LIMIT 1`), libraryID, locationID)
	return scanFileLifecycleOperation(row)
}

func (database *Database) RemoveFileCatalogMetadata(ctx context.Context, libraryID, locationID string) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var blobID string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT blob_id FROM file_locations WHERE id=? AND library_id=?`), locationID, libraryID).Scan(&blobID); errors.Is(err, sql.ErrNoRows) {
		return ErrFileLifecycleNotFound
	} else if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE file_locations SET catalog_excluded=TRUE,updated_at=? WHERE id=?`), formatTime(time.Now().UTC()), locationID); err != nil {
		return err
	}
	var remaining int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM file_locations WHERE library_id=? AND blob_id=? AND catalog_excluded=FALSE`), libraryID, blobID).Scan(&remaining); err != nil {
		return err
	}
	if remaining == 0 {
		var sceneID, renditionID string
		var managed bool
		err := tx.QueryRowContext(ctx, database.bind(`SELECT scene_id,rendition_id,managed FROM scanner_renditions WHERE library_id=? AND blob_id=?`), libraryID, blobID).Scan(&sceneID, &renditionID, &managed)
		if err == nil && managed {
			if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM renditions WHERE id=?`), renditionID); err != nil {
				return err
			}
			var remainingRenditions int
			if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM editions e
				JOIN presentations p ON p.edition_id=e.id JOIN renditions r ON r.presentation_id=p.id
				WHERE e.scene_id=?`), sceneID).Scan(&remainingRenditions); err != nil {
				return err
			}
			if remainingRenditions > 0 {
				// The scene keeps other renditions: a VR decision or an
				// administrator's correction bound to the removed rendition is
				// decided again.
				if err := database.queueVRReevaluationTx(ctx, tx, []string{sceneID}); err != nil {
					return err
				}
			}
			if remainingRenditions == 0 {
				rows, err := tx.QueryContext(ctx, database.bind(`SELECT source_scene_id FROM scene_identity_merges
					WHERE canonical_scene_id=?`), sceneID)
				if err != nil {
					return err
				}
				var mergedIDs []string
				for rows.Next() {
					var id string
					if err := rows.Scan(&id); err != nil {
						_ = rows.Close()
						return err
					}
					mergedIDs = append(mergedIDs, id)
				}
				if err := rows.Err(); err != nil {
					_ = rows.Close()
					return err
				}
				_ = rows.Close()
				for _, id := range mergedIDs {
					if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scenes WHERE id=?`), id); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scenes WHERE id=?`), sceneID); err != nil {
					return err
				}
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return tx.Commit()
}

func scanFileLifecycleOperation(row rowScanner) (FileLifecycleOperation, error) {
	var operation FileLifecycleOperation
	var modified, created, updated string
	if err := row.Scan(&operation.ID, &operation.LibraryID, &operation.SourceID, &operation.LocationID, &operation.Action, &operation.Status, &operation.FromRelativePath, &operation.ToRelativePath, &operation.BlobID, &operation.ExpectedSize, &modified, &operation.ActorSubjectDigest, &operation.ErrorCode, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return operation, ErrFileLifecycleNotFound
		}
		return operation, err
	}
	var err error
	operation.ExpectedModifiedAt, err = parseTime(modified)
	if err != nil {
		return operation, err
	}
	operation.CreatedAt, err = parseTime(created)
	if err != nil {
		return operation, err
	}
	operation.UpdatedAt, err = parseTime(updated)
	return operation, err
}
