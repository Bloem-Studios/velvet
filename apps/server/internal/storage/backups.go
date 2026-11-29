package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrBackupNotFound  = errors.New("backup not found")
	ErrRestoreConflict = errors.New("restore state conflict")
)

type InstallationBackup struct {
	ID, LibraryID, Status, ArtifactName, ArtifactSHA256, ErrorCode string
	FormatVersion                                                  int64
	SizeBytes                                                      int64
	Encrypted, IncludeManagedMedia                                 bool
	CreatedAt                                                      time.Time
	CompletedAt                                                    *time.Time
}

type InstallationRestoreRun struct {
	ID, BackupID, LibraryID, Status, PlanDigest, PlanJSON, ErrorCode string
	CreatedAt                                                        time.Time
	CompletedAt                                                      *time.Time
}

func (database *Database) StartInstallationBackup(ctx context.Context, libraryID string, encrypted, includeManaged bool) (InstallationBackup, error) {
	id, err := newUUIDv7()
	if err != nil {
		return InstallationBackup{}, err
	}
	now := time.Now().UTC()
	name := id + ".velvet-backup"
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO installation_backups
		(id,library_id,status,format_version,artifact_name,encrypted,include_managed_media,created_at)
		VALUES (?,?,?,?,?,?,?,?)`), id, strings.TrimSpace(libraryID), "running", 1, name, encrypted, includeManaged, now.Format(time.RFC3339Nano))
	if err != nil {
		return InstallationBackup{}, fmt.Errorf("start installation backup: %w", err)
	}
	return InstallationBackup{ID: id, LibraryID: libraryID, Status: "running", FormatVersion: 1, ArtifactName: name, Encrypted: encrypted, IncludeManagedMedia: includeManaged, CreatedAt: now}, nil
}

func (database *Database) RegisterInstallationBackup(ctx context.Context, item InstallationBackup) error {
	_, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO installation_backups
		(id,library_id,status,format_version,artifact_name,artifact_sha256,size_bytes,encrypted,include_managed_media,created_at,completed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`), item.ID, item.LibraryID, "completed", item.FormatVersion, item.ArtifactName, item.ArtifactSHA256, item.SizeBytes, item.Encrypted, item.IncludeManagedMedia, item.CreatedAt.Format(time.RFC3339Nano), item.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("register installation backup: %w", err)
	}
	return nil
}

func (database *Database) CompleteInstallationBackup(ctx context.Context, id, digest string, size int64) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_backups SET status='completed',artifact_sha256=?,size_bytes=?,completed_at=? WHERE id=? AND status='running'`), digest, size, now, id)
	if err != nil {
		return fmt.Errorf("complete installation backup: %w", err)
	}
	return requireOneBackupRow(result)
}

func (database *Database) FailInstallationBackup(ctx context.Context, id, code string) error {
	_, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_backups SET status='failed',error_code=?,completed_at=? WHERE id=? AND status='running'`), code, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("fail installation backup: %w", err)
	}
	return nil
}

func (database *Database) GetInstallationBackup(ctx context.Context, libraryID, id string) (InstallationBackup, error) {
	row := database.sql.QueryRowContext(ctx, database.bind(`SELECT id,library_id,status,format_version,artifact_name,artifact_sha256,size_bytes,encrypted,include_managed_media,error_code,created_at,completed_at FROM installation_backups WHERE id=? AND library_id=?`), id, libraryID)
	return scanInstallationBackup(row)
}

func (database *Database) ListInstallationBackups(ctx context.Context, libraryID string) ([]InstallationBackup, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id,library_id,status,format_version,artifact_name,artifact_sha256,size_bytes,encrypted,include_managed_media,error_code,created_at,completed_at FROM installation_backups WHERE library_id=? ORDER BY created_at DESC,id DESC LIMIT 100`), libraryID)
	if err != nil {
		return nil, fmt.Errorf("list installation backups: %w", err)
	}
	defer rows.Close()
	items := []InstallationBackup{}
	for rows.Next() {
		item, scanErr := scanInstallationBackup(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate installation backups: %w", err)
	}
	return items, nil
}

type scanner interface{ Scan(...any) error }

func scanInstallationBackup(row scanner) (InstallationBackup, error) {
	var item InstallationBackup
	var created string
	var completed sql.NullString
	err := row.Scan(&item.ID, &item.LibraryID, &item.Status, &item.FormatVersion, &item.ArtifactName, &item.ArtifactSHA256, &item.SizeBytes, &item.Encrypted, &item.IncludeManagedMedia, &item.ErrorCode, &created, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrBackupNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read installation backup: %w", err)
	}
	item.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if completed.Valid {
		v, _ := time.Parse(time.RFC3339Nano, completed.String)
		item.CompletedAt = &v
	}
	return item, nil
}

func (database *Database) CreateRestorePlan(ctx context.Context, backupID, libraryID, digest, planJSON string) (InstallationRestoreRun, error) {
	id, err := newUUIDv7()
	if err != nil {
		return InstallationRestoreRun{}, err
	}
	now := time.Now().UTC()
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO installation_restore_runs (id,backup_id,library_id,status,plan_digest,plan_json,created_at) VALUES (?,?,?,?,?,?,?)`), id, backupID, libraryID, "planned", digest, planJSON, now.Format(time.RFC3339Nano))
	if err != nil {
		return InstallationRestoreRun{}, fmt.Errorf("create restore plan: %w", err)
	}
	return InstallationRestoreRun{ID: id, BackupID: backupID, LibraryID: libraryID, Status: "planned", PlanDigest: digest, PlanJSON: planJSON, CreatedAt: now}, nil
}

func (database *Database) GetRestoreRun(ctx context.Context, id, libraryID string) (InstallationRestoreRun, error) {
	var item InstallationRestoreRun
	var created string
	var completed sql.NullString
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT id,backup_id,library_id,status,plan_digest,plan_json,error_code,created_at,completed_at FROM installation_restore_runs WHERE id=? AND library_id=?`), id, libraryID).Scan(&item.ID, &item.BackupID, &item.LibraryID, &item.Status, &item.PlanDigest, &item.PlanJSON, &item.ErrorCode, &created, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrBackupNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read restore run: %w", err)
	}
	item.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if completed.Valid {
		v, _ := time.Parse(time.RFC3339Nano, completed.String)
		item.CompletedAt = &v
	}
	return item, nil
}

func (database *Database) BeginRestoreApply(ctx context.Context, id, libraryID, digest string) error {
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_restore_runs SET status='running' WHERE id=? AND library_id=? AND status='planned' AND plan_digest=?`), id, libraryID, digest)
	if err != nil {
		return fmt.Errorf("begin restore apply: %w", err)
	}
	if err = requireOneBackupRow(result); err != nil {
		return ErrRestoreConflict
	}
	return nil
}
func (database *Database) CompleteRestoreApply(ctx context.Context, id string) error {
	_, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_restore_runs SET status='completed',completed_at=? WHERE id=? AND status='running'`), time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}
func (database *Database) FailRestoreApply(ctx context.Context, id, code string) error {
	_, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_restore_runs SET status='failed',error_code=?,completed_at=? WHERE id=? AND status='running'`), code, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

func (database *Database) RecoverInterruptedInstallationOperations(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_backups SET status='failed',error_code='interrupted',completed_at=? WHERE status='running'`), now); err != nil {
		return fmt.Errorf("recover interrupted backups: %w", err)
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE installation_restore_runs SET status='failed',error_code='interrupted',completed_at=? WHERE status='running'`), now); err != nil {
		return fmt.Errorf("recover interrupted restores: %w", err)
	}
	return nil
}
func requireOneBackupRow(result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrRestoreConflict
	}
	return nil
}
