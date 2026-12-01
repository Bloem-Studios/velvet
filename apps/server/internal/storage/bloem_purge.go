package storage

// Bloem: removing the catalog entries of files a scan marked missing, for a library whose source moved
// (docs/superpowers/plans/2026-12-01-bloem-softcore-hardcore-split.md). Upstream's metadata-only removal
// (RemoveFileCatalogMetadata) is the transaction used for each file; its API refuses read-only sources
// because it resolves the file on disk first, which a missing file on a read-only share cannot pass.

import (
	"context"
	"errors"
)

// ErrBloemLibraryNotFound is returned for a library id that does not exist.
var ErrBloemLibraryNotFound = errors.New("library not found")

// BloemMissingFiles counts a library's missing files (available = false, not yet excluded) and the scenes
// that removing them would delete: scenes with a missing file and no available one left in the library.
type BloemMissingFiles struct {
	Locations int
	Scenes    int
}

func (database *Database) bloemLibraryExists(ctx context.Context, libraryID string) error {
	var exists bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM libraries WHERE id=?)`),
		libraryID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrBloemLibraryNotFound
	}
	return nil
}

// BloemLibraryScanActive reports whether the library has a queued or running scan (scan_jobs.active_key is
// set while a scan is active). A scan marks files missing only when it finishes, so a purge waits for it.
func (database *Database) BloemLibraryScanActive(ctx context.Context, libraryID string) (bool, error) {
	if err := database.bloemLibraryExists(ctx, libraryID); err != nil {
		return false, err
	}
	var active bool
	err := database.sql.QueryRowContext(ctx, database.bind(
		`SELECT EXISTS (SELECT 1 FROM scan_jobs WHERE library_id=? AND active_key IS NOT NULL)`), libraryID).Scan(&active)
	return active, err
}

// BloemPreviewMissingFiles counts what BloemPurgeMissingFiles would remove.
func (database *Database) BloemPreviewMissingFiles(ctx context.Context, libraryID string) (BloemMissingFiles, error) {
	var preview BloemMissingFiles
	if err := database.bloemLibraryExists(ctx, libraryID); err != nil {
		return preview, err
	}
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM file_locations
		WHERE library_id=? AND NOT available AND NOT catalog_excluded`), libraryID).Scan(&preview.Locations); err != nil {
		return preview, err
	}
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(DISTINCT r.scene_id) FROM scanner_renditions r
		WHERE r.library_id=? AND r.managed
		AND EXISTS (SELECT 1 FROM file_locations fl WHERE fl.library_id=r.library_id AND fl.blob_id=r.blob_id
			AND NOT fl.available AND NOT fl.catalog_excluded)
		AND NOT EXISTS (SELECT 1 FROM scanner_renditions r2 JOIN file_locations fl ON fl.blob_id=r2.blob_id
			AND fl.library_id=r2.library_id
			WHERE r2.library_id=r.library_id AND r2.scene_id=r.scene_id AND fl.available AND NOT fl.catalog_excluded)`),
		libraryID).Scan(&preview.Scenes)
	return preview, err
}

// BloemLibrarySceneCount counts the library's scenes.
func (database *Database) BloemLibrarySceneCount(ctx context.Context, libraryID string) (int, error) {
	var count int
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scenes WHERE library_id=?`),
		libraryID).Scan(&count)
	return count, err
}

// BloemPurgeMissingFiles removes up to limit of the library's missing files from the catalog, one
// RemoveFileCatalogMetadata transaction each (the file location is excluded; its rendition, and the scene
// when nothing is left, are deleted). It never touches the files. It returns how many it removed; on an
// error, those removed before it stay removed.
func (database *Database) BloemPurgeMissingFiles(ctx context.Context, libraryID string, limit int) (int, error) {
	if err := database.bloemLibraryExists(ctx, libraryID); err != nil {
		return 0, err
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id FROM file_locations
		WHERE library_id=? AND NOT available AND NOT catalog_excluded ORDER BY id LIMIT ?`), libraryID, limit)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	removed := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if err := database.RemoveFileCatalogMetadata(ctx, libraryID, id); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
