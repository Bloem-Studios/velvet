package storage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Scan presence records the paths a scan walked whose stored location and
// inventory rows already matched what the scan found, so the scan did not
// rewrite them. A recorded path counts as seen by that scan exactly as a row
// stamped with the scan's ID does: removal detection (CompleteScanJob) does not
// mark it missing, and a resumed scan claims it as verified.
//
// One row holds the path hashes of one discovery batch for one source, so an
// unchanged library costs a few rows per scan instead of several per file.

const scanPathHashLength = 64

// scanPresence is the set of recorded path hashes by source.
type scanPresence map[string]map[string]struct{}

func (presence scanPresence) contains(sourceID, pathHash string) bool {
	_, found := presence[sourceID][pathHash]
	return found
}

func (database *Database) recordScanPresenceTx(ctx context.Context, tx *sql.Tx, files []DiscoveredFile) error {
	type batchKey struct{ scanID, libraryID, sourceID string }
	batches := map[batchKey][]string{}
	order := []batchKey{}
	for _, file := range files {
		key := batchKey{file.ScanID, file.LibraryID, file.SourceID}
		if _, found := batches[key]; !found {
			order = append(order, key)
		}
		batches[key] = append(batches[key], hashLocator(file.RelativePath))
	}
	now := formatTime(time.Now().UTC())
	for _, key := range order {
		id, err := newUUID()
		if err != nil {
			return fmt.Errorf("create scan presence identifier: %w", err)
		}
		hashes := batches[key]
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO scan_presence_batches
			(id,scan_id,library_id,source_id,path_count,path_hashes,created_at) VALUES (?,?,?,?,?,?,?)`),
			id, key.scanID, key.libraryID, key.sourceID, len(hashes), strings.Join(hashes, ""), now); err != nil {
			return fmt.Errorf("record scan presence: %w", err)
		}
	}
	return nil
}

func (database *Database) loadScanPresenceTx(ctx context.Context, tx *sql.Tx, scanIDs []string) (scanPresence, error) {
	presence := scanPresence{}
	if len(scanIDs) == 0 {
		return presence, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(scanIDs)), ",")
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT source_id,path_hashes FROM scan_presence_batches
		WHERE scan_id IN (`+placeholders+`)`), appendStringArguments(scanIDs)...)
	if err != nil {
		return nil, fmt.Errorf("load scan presence: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sourceID, packed string
		if err := rows.Scan(&sourceID, &packed); err != nil {
			return nil, fmt.Errorf("scan scan presence: %w", err)
		}
		if len(packed)%scanPathHashLength != 0 {
			return nil, fmt.Errorf("load scan presence: malformed path hashes")
		}
		hashes := presence[sourceID]
		if hashes == nil {
			hashes = map[string]struct{}{}
			presence[sourceID] = hashes
		}
		for offset := 0; offset < len(packed); offset += scanPathHashLength {
			hashes[packed[offset:offset+scanPathHashLength]] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scan presence: %w", err)
	}
	return presence, nil
}

// discardUnresumableScanPresenceTx removes a terminal scan's presence unless the
// scan was cancelled during verification, which a later scan may resume.
func (database *Database) discardUnresumableScanPresenceTx(ctx context.Context, executor scanJobExecer, scanID string) error {
	if _, err := executor.ExecContext(ctx, database.bind(`DELETE FROM scan_presence_batches WHERE scan_id=?
		AND NOT EXISTS (SELECT 1 FROM scan_jobs WHERE id=? AND status=? AND phase IN (?,?))`),
		scanID, scanID, ScanJobCancelled, ScanPhaseVerifying, ScanPhaseReconciling); err != nil {
		return fmt.Errorf("discard scan presence: %w", err)
	}
	return nil
}

// markUnobservedMissingTx marks the available rows of a location table that the
// scan neither stamped nor recorded as present, and returns how many it marked.
func (database *Database) markUnobservedMissingTx(ctx context.Context, tx *sql.Tx, table, libraryID string,
	sourceIDs []string, scanID string, presence scanPresence, now time.Time) (int64, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(sourceIDs)), ",")
	unobserved := `library_id=? AND source_id IN (` + placeholders + `) AND (last_scan_id IS NULL OR last_scan_id<>?) AND available=?`
	filter := append([]any{libraryID}, appendStringArguments(sourceIDs, scanID, true)...)
	stamp := []any{false, formatTime(now), formatTime(now)}
	if len(presence) == 0 {
		result, err := tx.ExecContext(ctx, database.bind(`UPDATE `+table+` SET available=?,missing_at=?,updated_at=?
			WHERE `+unobserved), append(stamp, filter...)...)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id,source_id,path_hash FROM `+table+` WHERE `+unobserved), filter...)
	if err != nil {
		return 0, err
	}
	missing := []string{}
	for rows.Next() {
		var id, sourceID, pathHash string
		if err := rows.Scan(&id, &sourceID, &pathHash); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if !presence.contains(sourceID, pathHash) {
			missing = append(missing, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	sort.Strings(missing)
	var marked int64
	for start := 0; start < len(missing); start += 400 {
		chunk := missing[start:min(start+400, len(missing))]
		ids := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		result, err := tx.ExecContext(ctx, database.bind(`UPDATE `+table+` SET available=?,missing_at=?,updated_at=?
			WHERE id IN (`+ids+`) AND available=?`), append(append(stamp, appendStringArguments(chunk)...), true)...)
		if err != nil {
			return 0, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		marked += changed
	}
	return marked, nil
}

// carryScanPresenceTx gives a resumed scan the presence of the cancelled scans it
// resumes and returns how many recorded paths are verified and not already
// claimed through a stamped inventory row.
func (database *Database) carryScanPresenceTx(ctx context.Context, tx *sql.Tx, newScanID string, priorScanIDs []string) (int64, error) {
	presence, err := database.loadScanPresenceTx(ctx, tx, priorScanIDs)
	if err != nil || len(presence) == 0 {
		return 0, err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(priorScanIDs)), ",")
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT source_id,path_hash FROM scan_inventory_entries
		WHERE last_scan_id IN (`+placeholders+`) AND blob_id IS NOT NULL AND verified_at IS NOT NULL`),
		appendStringArguments(priorScanIDs)...)
	if err != nil {
		return 0, fmt.Errorf("list stamped cancelled scan inventory: %w", err)
	}
	stamped := scanPresence{}
	for rows.Next() {
		var sourceID, pathHash string
		if err := rows.Scan(&sourceID, &pathHash); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan stamped cancelled scan inventory: %w", err)
		}
		if stamped[sourceID] == nil {
			stamped[sourceID] = map[string]struct{}{}
		}
		stamped[sourceID][pathHash] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("iterate stamped cancelled scan inventory: %w", err)
	}
	_ = rows.Close()
	var carried int64
	for sourceID, hashes := range presence {
		for pathHash := range hashes {
			if !stamped.contains(sourceID, pathHash) {
				carried++
			}
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE scan_presence_batches SET scan_id=?
		WHERE scan_id IN (`+placeholders+`)`), append([]any{newScanID}, appendStringArguments(priorScanIDs)...)...); err != nil {
		return 0, fmt.Errorf("carry scan presence: %w", err)
	}
	return carried, nil
}

func (database *Database) scanPresenceCount(ctx context.Context, scanID string) (int64, error) {
	var count sql.NullInt64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT SUM(path_count) FROM scan_presence_batches
		WHERE scan_id=?`), scanID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count scan presence: %w", err)
	}
	return count.Int64, nil
}
