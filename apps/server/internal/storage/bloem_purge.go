package storage

// Bloem: removing the catalog entries of files a scan marked missing, for a library whose source moved
// (docs/superpowers/plans/2026-12-01-bloem-softcore-hardcore-split.md). Upstream's metadata-only removal
// (RemoveFileCatalogMetadata) is the transaction used for each file; its API refuses read-only sources
// because it resolves the file on disk first, which a missing file on a read-only share cannot pass.
//
// A purge makes a scan's "missing" permanent, so it runs only when that verdict can be trusted
// (BloemPurgeCheck): the latest scan completed cleanly, after the last change to any source, nothing could
// have resumed a stale canceled scan in its place (a resumed scan does not walk, and marks every file it did
// not claim missing), no scan or path scan is queued or running, and every video under the library's sources
// is in the catalog as available.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
)

// ErrBloemLibraryNotFound is returned for a library id that does not exist.
var ErrBloemLibraryNotFound = errors.New("library not found")

// ErrBloemPurgeScanStarted stops a purge when a scan of the library starts while it runs.
var ErrBloemPurgeScanStarted = errors.New("a scan of the library started during the purge")

// The reasons a purge is refused (BloemPurgeBlock.Code), each answered as a 409 with that code.
const (
	BloemPurgeScanActive        = "scan_active"
	BloemPurgePathScanActive    = "purge_path_scan_active"
	BloemPurgeNoCompletedScan   = "purge_scan_not_completed"
	BloemPurgeScanFailedFiles   = "purge_scan_failed_files"
	BloemPurgeScanBeforeSource  = "purge_scan_predates_source"
	BloemPurgeResumableScan     = "purge_resumable_scan"
	BloemPurgeFilesNotInCatalog = "purge_files_not_in_catalog"
	BloemPurgeSourceUnreadable  = "purge_source_unreadable"
)

// bloemPurgeSampleLimit caps the paths a check names.
const bloemPurgeSampleLimit = 5

// bloemVideoExtensions are the video extensions of the scanner's media filter (scanner.isMediaPath); the
// purge deletes scenes, so the on-disk check looks at videos. TestBloemVideoExtensionsAreScannerMedia keeps
// them inside the scanner's set.
var bloemVideoExtensions = []string{".mp4", ".mkv", ".webm", ".mov", ".m4v", ".avi", ".wmv", ".flv", ".mpg",
	".mpeg", ".ts", ".m2ts", ".mts", ".vob", ".3gp", ".ogv", ".asf", ".divx", ".rm", ".rmvb"}

// BloemVideoExtensions returns the extensions the on-disk check counts.
func BloemVideoExtensions() []string { return append([]string(nil), bloemVideoExtensions...) }

func bloemIsVideoPath(path string) bool {
	extension := strings.ToLower(filepath.Ext(path))
	for _, candidate := range bloemVideoExtensions {
		if extension == candidate {
			return true
		}
	}
	return false
}

// BloemMissingFiles counts a library's missing files (available = false, not yet excluded) and the scenes
// that removing them would delete: scenes with a missing file and no available one left in the library.
type BloemMissingFiles struct {
	Locations int
	Scenes    int
}

// BloemLastScan is the library's latest scan, as the purge judges it.
type BloemLastScan struct {
	ID            string
	Status        string
	Phase         string
	ObservedFiles int64
	MissingFiles  int64
	FailedFiles   int64
	CreatedAt     time.Time
	CompletedAt   *time.Time
}

// BloemPurgeBlock is one reason the purge is refused now.
type BloemPurgeBlock struct {
	Code    string
	Message string
}

// BloemPurgeCheck is what decides whether the library's missing files may be purged now.
type BloemPurgeCheck struct {
	LastScan *BloemLastScan
	// FilesNotInCatalog counts videos under the library's enabled sources that have no available
	// catalog row (and no row an administrator excluded); -1 when a source could not be read.
	FilesNotInCatalog int
	Blocks            []BloemPurgeBlock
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

// BloemPurgeCheck reads the library's last scan and every reason a purge would be refused now.
func (database *Database) BloemPurgeCheck(ctx context.Context, libraryID string) (BloemPurgeCheck, error) {
	var check BloemPurgeCheck
	if err := database.bloemLibraryExists(ctx, libraryID); err != nil {
		return check, err
	}
	block := func(code, format string, args ...any) {
		check.Blocks = append(check.Blocks, BloemPurgeBlock{Code: code, Message: fmt.Sprintf(format, args...)})
	}

	var scanActive bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scan_jobs
		WHERE library_id=? AND active_key IS NOT NULL)`), libraryID).Scan(&scanActive); err != nil {
		return check, fmt.Errorf("read active scan: %w", err)
	}
	if scanActive {
		block(BloemPurgeScanActive, "The library has a queued or running scan; purge once it has finished.")
	}
	var pathScans int
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM operational_jobs
		WHERE library_id=? AND job_type=? AND status IN (?,?,?)`), libraryID, JobTypePathScan, JobQueued, JobRunning,
		JobCancelling).Scan(&pathScans); err != nil {
		return check, fmt.Errorf("read active path scans: %w", err)
	}
	if pathScans > 0 {
		block(BloemPurgePathScanActive, "The library has %d queued or running path scan(s); purge once they have finished.",
			pathScans)
	}

	last, err := scanScanJob(database.sql.QueryRowContext(ctx, database.bind(`SELECT `+scanJobColumns+`
		FROM scan_jobs WHERE library_id=? ORDER BY created_at DESC, id DESC LIMIT 1`), libraryID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return check, fmt.Errorf("read latest scan: %w", err)
	}
	if err == nil {
		check.LastScan = &BloemLastScan{ID: last.ID, Status: string(last.Status), Phase: string(last.Phase),
			ObservedFiles: last.Counters.ObservedFiles, MissingFiles: last.Counters.MissingFiles,
			FailedFiles: last.Counters.FailedFiles, CreatedAt: last.CreatedAt, CompletedAt: last.CompletedAt}
	}
	switch {
	case check.LastScan == nil:
		block(BloemPurgeNoCompletedScan, "The library has never been scanned.")
	case last.Status != ScanJobCompleted:
		block(BloemPurgeNoCompletedScan, "The latest scan (%s) is %s, not completed.", last.ID, last.Status)
	}
	if check.LastScan != nil && last.Counters.FailedFiles > 0 {
		block(BloemPurgeScanFailedFiles, "The latest scan (%s) could not read %d file(s); a file it could not read may "+
			"have been marked missing.", last.ID, last.Counters.FailedFiles)
	}

	sources, err := database.ListLibrarySourcesByLibrary(ctx, libraryID)
	if err != nil {
		return check, err
	}
	if check.LastScan != nil {
		for _, source := range sources {
			// The scan must have been queued after the source last changed, so it walked the source as it is.
			if last.CreatedAt.After(source.UpdatedAt) {
				continue
			}
			// Velvet writes its system-managed sources itself (performer gallery images, artwork), bumping them at
			// any time; one the purge would remove nothing from does not make the walk stale.
			if source.SystemManaged {
				var missing bool
				if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM file_locations
					WHERE source_id=? AND library_id=? AND NOT available AND NOT catalog_excluded)`), source.ID,
					libraryID).Scan(&missing); err != nil {
					return check, fmt.Errorf("read missing files of source: %w", err)
				}
				if !missing {
					continue
				}
			}
			block(BloemPurgeScanBeforeSource, "The latest scan (%s) was queued at %s, before source %q changed at %s; "+
				"scan again.", last.ID, formatTime(last.CreatedAt), source.Name, formatTime(source.UpdatedAt))
		}
	}

	// A canceled scan that stopped while verifying, with inventory or presence still carrying its id, is resumed
	// by the library's next scan instead of a walk (PrepareCancelledScanResume); that scan marks every file it
	// did not claim missing. Upstream leaves such ids behind after a resume, so one bad scan can follow.
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT sj.id FROM scan_jobs sj
		WHERE sj.library_id=? AND sj.status=? AND sj.phase IN (?,?) AND (
			EXISTS (SELECT 1 FROM scan_inventory_entries si WHERE si.last_scan_id=sj.id)
			OR EXISTS (SELECT 1 FROM scan_presence_batches sp WHERE sp.scan_id=sj.id))
		ORDER BY sj.created_at, sj.id`), libraryID, ScanJobCancelled, ScanPhaseVerifying, ScanPhaseReconciling)
	if err != nil {
		return check, fmt.Errorf("read resumable scans: %w", err)
	}
	resumable := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return check, err
		}
		resumable = append(resumable, id)
	}
	if err := rows.Close(); err != nil {
		return check, err
	}
	if err := rows.Err(); err != nil {
		return check, err
	}
	if len(resumable) > 0 {
		block(BloemPurgeResumableScan, "Canceled scan(s) %s can still be resumed: the next scan may resume instead of "+
			"walking and mark present files missing. Scan until this clears and a full scan has completed.",
			strings.Join(resumable, ", "))
	}

	notInCatalog, samples, unreadable, err := database.bloemVideosNotInCatalog(ctx, sources)
	if err != nil {
		return check, err
	}
	check.FilesNotInCatalog = notInCatalog
	if unreadable != "" {
		check.FilesNotInCatalog = -1
		block(BloemPurgeSourceUnreadable, "A source could not be read for the on-disk check: %s", unreadable)
	} else if notInCatalog > 0 {
		block(BloemPurgeFilesNotInCatalog, "%d video(s) under the library's sources are not in the catalog as available "+
			"(e.g. %s); the last scan did not see them. Scan again.", notInCatalog, strings.Join(samples, ", "))
	}
	return check, nil
}

// bloemVideosNotInCatalog walks the library's enabled filesystem sources as the scanner does and counts the
// videos whose location row is neither available nor excluded by an administrator. It returns the count, up to
// bloemPurgeSampleLimit of their paths, and a description of the first source that could not be read.
func (database *Database) bloemVideosNotInCatalog(ctx context.Context, sources []LibrarySource) (int, []string,
	string, error) {
	count := 0
	samples := []string{}
	for _, source := range sources {
		if !source.Enabled || source.Kind != LibrarySourceKindFilesystem {
			continue
		}
		known := map[string]bool{}
		rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT path_hash FROM file_locations
			WHERE source_id=? AND (available OR catalog_excluded)`), source.ID)
		if err != nil {
			return 0, nil, "", fmt.Errorf("read catalogued locations: %w", err)
		}
		for rows.Next() {
			var hash string
			if err := rows.Scan(&hash); err != nil {
				_ = rows.Close()
				return 0, nil, "", err
			}
			known[hash] = true
		}
		if err := rows.Close(); err != nil {
			return 0, nil, "", err
		}
		if err := rows.Err(); err != nil {
			return 0, nil, "", err
		}
		root, err := sourceroot.Resolve(source.Locator)
		if err != nil {
			return 0, nil, fmt.Sprintf("source %q: %v", source.Name, err), nil
		}
		walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() && entry.Name() == ".velvet-trash" {
				return filepath.SkipDir
			}
			if entry.IsDir() || !bloemIsVideoPath(path) || !entry.Type().IsRegular() {
				return nil
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			if !known[hashLocator(relative)] {
				count++
				if len(samples) < bloemPurgeSampleLimit {
					samples = append(samples, relative)
				}
			}
			return nil
		})
		if walkErr != nil {
			if ctx.Err() != nil {
				return 0, nil, "", ctx.Err()
			}
			return 0, nil, fmt.Sprintf("source %q: %v", source.Name, walkErr), nil
		}
	}
	return count, samples, "", nil
}

// BloemPreviewMissingFiles counts what BloemPurgeMissingFiles would remove. Scenes counts scenes the scanner
// manages; a scene that also holds a rendition the scanner does not manage is counted but kept, and merged
// scene identities deleted with a scene are not counted (scenesBefore - scenesAfter shows both).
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

// BloemLibrarySceneCount counts the library's scenes (merged identities included).
func (database *Database) BloemLibrarySceneCount(ctx context.Context, libraryID string) (int, error) {
	var count int
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scenes WHERE library_id=?`),
		libraryID).Scan(&count)
	return count, err
}

// bloemPurgeScanCheckEvery is how many removals pass between checks for a scan that started meanwhile.
const bloemPurgeScanCheckEvery = 100

// BloemPurgeMissingFiles removes up to limit of the library's missing files from the catalog, one
// RemoveFileCatalogMetadata transaction each (the file location is excluded; its rendition, and the scene
// when nothing is left, are deleted). It never touches the files. A location that became available or was
// excluded since the list was read is skipped; a scan of the library that starts meanwhile stops it
// (ErrBloemPurgeScanStarted). It returns how many it removed; on an error, those removed before it stay removed.
// Callers check BloemPurgeCheck first.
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
	for index, id := range ids {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if index%bloemPurgeScanCheckEvery == 0 {
			var active bool
			if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scan_jobs
				WHERE library_id=? AND active_key IS NOT NULL) OR EXISTS (SELECT 1 FROM operational_jobs
				WHERE library_id=? AND job_type=? AND status IN (?,?,?))`), libraryID, libraryID, JobTypePathScan,
				JobQueued, JobRunning, JobCancelling).Scan(&active); err != nil {
				return removed, err
			}
			if active {
				return removed, ErrBloemPurgeScanStarted
			}
		}
		var stillMissing bool
		if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT NOT available AND NOT catalog_excluded
			FROM file_locations WHERE id=?`), id).Scan(&stillMissing); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return removed, err
		}
		if !stillMissing {
			continue
		}
		if err := database.RemoveFileCatalogMetadata(ctx, libraryID, id); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
