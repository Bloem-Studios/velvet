package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ImportManualArtwork records an operator-supplied original in a hidden,
// system-managed source. It deliberately does not create a catalog image.
func (database *Database) ImportManualArtwork(ctx context.Context, libraryID, sourceRoot, relativePath,
	sha256 string, size int64, observedAt time.Time) (string, error) {
	libraryID = strings.TrimSpace(libraryID)
	sourceRoot = filepath.Clean(strings.TrimSpace(sourceRoot))
	relativePath = filepath.ToSlash(filepath.Clean(strings.TrimSpace(relativePath)))
	sha256 = strings.ToLower(strings.TrimSpace(sha256))
	if libraryID == "" || !filepath.IsAbs(sourceRoot) || relativePath == "." || relativePath == "" ||
		filepath.IsAbs(relativePath) || relativePath == ".." || strings.HasPrefix(relativePath, "../") ||
		!lowerHexDigest(sha256) || size < 1 {
		return "", ErrArtworkInvalid
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}

	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin manual artwork import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var libraryExists int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM libraries WHERE id=?`), libraryID).Scan(&libraryExists); err != nil {
		return "", fmt.Errorf("find manual artwork library: %w", err)
	}
	if libraryExists == 0 {
		return "", ErrLibraryNotFound
	}

	sourceID, err := database.ensureManualArtworkSourceTx(ctx, tx, libraryID, sourceRoot, observedAt)
	if err != nil {
		return "", err
	}
	blobID, err := database.ensureManualArtworkBlobTx(ctx, tx, sha256, size, observedAt)
	if err != nil {
		return "", err
	}
	if err := database.upsertProviderLocationTx(ctx, tx, libraryID, sourceID, blobID, ProviderGalleryFile{
		RelativePath: relativePath, SHA256: sha256, Size: size,
	}, observedAt); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit manual artwork import: %w", err)
	}
	return blobID, nil
}

func (database *Database) ensureManualArtworkSourceTx(ctx context.Context, tx *sql.Tx, libraryID, locator string,
	now time.Time) (string, error) {
	locatorDigest := hashLocator(libraryID + "\x00" + locator)
	var sourceID string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT s.id FROM library_sources s
		JOIN library_source_memberships m ON m.source_id=s.id WHERE m.library_id=? AND s.locator_hash=?`),
		libraryID, locatorDigest).Scan(&sourceID)
	if err == nil {
		return sourceID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("find manual artwork source: %w", err)
	}
	sourceID, err = newUUIDv7()
	if err != nil {
		return "", err
	}
	// Bloem: the root's folder is part of the name, so local-nfo and manual-artwork sources of one library
	// don't collide on library_sources' unique name (existing rows are found by locator above).
	name := "Manual artwork " + libraryID + " (" + filepath.Base(locator) + ")"
	stamp := formatTime(now)
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO library_sources
		(id,name,name_key,kind,locator,locator_hash,enabled,writable,system_managed,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`), sourceID, name, strings.ToLower(name), LibrarySourceKindFilesystem,
		locator, locatorDigest, true, false, true, stamp, stamp); err != nil {
		return "", fmt.Errorf("create manual artwork source: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO library_source_memberships (library_id,source_id)
		VALUES (?,?)`), libraryID, sourceID); err != nil {
		return "", fmt.Errorf("attach manual artwork source: %w", err)
	}
	return sourceID, nil
}

func (database *Database) ensureManualArtworkBlobTx(ctx context.Context, tx *sql.Tx, digest string, size int64,
	now time.Time) (string, error) {
	var blobID string
	var existingSize int64
	err := tx.QueryRowContext(ctx, database.bind(`SELECT id,size_bytes FROM media_blobs WHERE sha256=?`), digest).
		Scan(&blobID, &existingSize)
	if err == nil {
		if existingSize != size {
			return "", ErrArtworkInvalid
		}
		return blobID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("find manual artwork blob: %w", err)
	}
	blobID, err = newUUIDv7()
	if err != nil {
		return "", err
	}
	stamp := formatTime(now)
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO media_blobs (id,sha256,size_bytes,created_at)
		VALUES (?,?,?,?)`), blobID, digest, size, stamp); err != nil {
		return "", fmt.Errorf("create manual artwork blob: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO media_inspections
		(blob_id,status,attempt_count,audio_streams_json,hardware_acceleration_used,created_at,updated_at)
		VALUES (?,?,0,'[]',?,?,?)`), blobID, InspectionPending, false, stamp, stamp); err != nil {
		return "", fmt.Errorf("queue manual artwork inspection: %w", err)
	}
	return blobID, nil
}
