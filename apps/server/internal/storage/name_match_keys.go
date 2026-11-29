package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// Name match keys (2026-11-09). Scene-data linking decides that a
// provider's studio, performer or tag is a local entity when their names, or
// a local AKA, have the same namekey.Key. Displayed names are never changed.
//
//   - catalog_entities.match_key is the entity name's key, written with every
//     insert and rename. name_key (lower case, used for sorting) is unchanged.
//   - metadata_claim_match_keys and metadata_override_match_keys hold the key
//     of every AKA in an aliases claim or override, written with the claim
//     or override. An aliases value with no AKA gets one empty key, so every
//     keyed value has a row.
//
// Rows from before the keys existed, or keyed under an older namekey.Version,
// are keyed again by BackfillNameMatchKeys in the background. Until it
// finishes, matching stays correct: entity names are compared by name, and
// AKAs are read from the claims themselves rather than from the key tables.

// nameMatchKeysReadySetting records the namekey.Version BackfillNameMatchKeys
// last finished.
const nameMatchKeysReadySetting = "scene_linking.name_match_keys_ready"

// nameMatchKeyCursorSetting is a backfill phase's progress: the version it
// keys under and the last id it committed, written with each batch.
func nameMatchKeyCursorSetting(phase string) string {
	return "scene_linking.name_match_keys_cursor." + phase
}

// akaMatchKeys are the distinct keys of an aliases value: a JSON list of
// names, or one string of names separated by new lines.
func akaMatchKeys(value string) []string {
	keys := []string{}
	for _, alias := range decodeAKAs(value) {
		if key := namekey.Key(alias); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		keys = append(keys, "")
	}
	return keys
}

func decodeAKAs(value string) []string {
	var list []string
	if json.Unmarshal([]byte(value), &list) == nil {
		return list
	}
	var single string
	if json.Unmarshal([]byte(value), &single) == nil {
		return strings.Split(single, "\n")
	}
	return nil
}

// recordAKAMatchKeysTx writes the AKA keys of an aliases claim or override.
// table is metadata_claim_match_keys or metadata_override_match_keys.
func (database *Database) recordAKAMatchKeysTx(ctx context.Context, tx *sql.Tx, table, column, id, field,
	value string) error {
	if field != "aliases" {
		return nil
	}
	for _, key := range akaMatchKeys(value) {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO `+table+` (`+column+`,match_key) VALUES (?,?)
			ON CONFLICT DO NOTHING`), id, key); err != nil {
			return fmt.Errorf("record aka match key: %w", err)
		}
	}
	return nil
}

func (database *Database) recordClaimAKAKeysTx(ctx context.Context, tx *sql.Tx, claimID, field, value string) error {
	return database.recordAKAMatchKeysTx(ctx, tx, "metadata_claim_match_keys", "claim_id", claimID, field, value)
}

func (database *Database) recordOverrideAKAKeysTx(ctx context.Context, tx *sql.Tx, overrideID, field, value string) error {
	return database.recordAKAMatchKeysTx(ctx, tx, "metadata_override_match_keys", "override_id", overrideID, field, value)
}

// nameMatchKeysReady reports whether every row is keyed under the current
// namekey.Version. It is read from storage until it holds, then remembered.
func (database *Database) nameMatchKeysReady(ctx context.Context, querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (bool, error) {
	if database.nameKeysReady.Load() {
		return true, nil
	}
	var value string
	err := querier.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`),
		nameMatchKeysReadySetting).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read name match key state: %w", err)
	}
	database.nameKeysReady.Store(value == namekey.Version)
	return value == namekey.Version, nil
}

// nameMatchKeyBatchCommitted, when set by a test, hears each committed batch.
var nameMatchKeyBatchCommitted func(phase, from, to string)

// nameMatchKeyPageRead, when set by a test, runs after a batch read its page
// and before it writes any key.
var nameMatchKeyPageRead func(phase string)

// nameMatchKeyBatch is how many rows one backfill transaction keys.
const nameMatchKeyBatch = 500

// nameMatchKeyPhase is one table the backfill keys: entity names, or the
// AKAs of aliases claims or overrides.
type nameMatchKeyPhase struct {
	name, table, keys, column string
}

var nameMatchKeyPhases = []nameMatchKeyPhase{
	{name: "entities", table: "catalog_entities"},
	{name: "claims", table: "relational_metadata_claims", keys: "metadata_claim_match_keys", column: "claim_id"},
	{name: "overrides", table: "metadata_overrides", keys: "metadata_override_match_keys", column: "override_id"},
}

// BackfillNameMatchKeys keys every entity name and AKA under the current
// namekey.Version, walking each table by primary key in batches of batch rows.
// Each batch is one transaction that also records how far it got, so an
// interrupted pass, even across a restart, resumes after the last committed
// batch. It then records the version as ready and returns true; a cancelled
// context stops it between batches.
func (database *Database) BackfillNameMatchKeys(ctx context.Context, batch int) (bool, error) {
	if batch < 1 {
		batch = nameMatchKeyBatch
	}
	if ready, err := database.nameMatchKeysReady(ctx, database.sql); err != nil || ready {
		return ready, err
	}
	// A batch is short and always runs to its commit or rollback: stopping
	// cancels ctx, which is checked between batches, never inside one. A
	// transaction cancelled mid-write is rolled back on another goroutine,
	// which can still hold its locks after the server's Close returns.
	work := context.WithoutCancel(ctx)
	for _, phase := range nameMatchKeyPhases {
		after, err := database.nameMatchKeyCursor(ctx, phase.name)
		if err != nil {
			return false, err
		}
		for {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			next, count, err := database.backfillNameMatchKeyBatch(work, phase, after, batch)
			if err != nil {
				return false, err
			}
			if nameMatchKeyBatchCommitted != nil && count > 0 {
				nameMatchKeyBatchCommitted(phase.name, after, next)
			}
			if count < batch {
				break
			}
			after = next
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	tx, err := database.sql.BeginTx(work, nil)
	if err != nil {
		return false, fmt.Errorf("begin name match key completion: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.writeNameMatchKeySettingTx(work, tx, nameMatchKeysReadySetting, namekey.Version); err != nil {
		return false, err
	}
	for _, phase := range nameMatchKeyPhases {
		if _, err := tx.ExecContext(work, database.bind(`DELETE FROM server_settings WHERE key=?`),
			nameMatchKeyCursorSetting(phase.name)); err != nil {
			return false, fmt.Errorf("clear name match key cursor: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit name match key completion: %w", err)
	}
	database.nameKeysReady.Store(true)
	return true, nil
}

// nameMatchKeyCursor is the last id a phase committed under the current
// version, or "" to start the phase from the beginning.
func (database *Database) nameMatchKeyCursor(ctx context.Context, phase string) (string, error) {
	var value string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`),
		nameMatchKeyCursorSetting(phase)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read name match key cursor: %w", err)
	}
	version, after, found := strings.Cut(value, "|")
	if !found || version != namekey.Version {
		return "", nil
	}
	return after, nil
}

func (database *Database) writeNameMatchKeySettingTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		key, value, formatTime(database.claimResolutionNow())); err != nil {
		return fmt.Errorf("record name match key progress: %w", err)
	}
	return nil
}

// backfillNameMatchKeyBatch keys one page of a phase's rows after the id
// after, in id order, and records the page's last id in the same
// transaction. An entity gets its current key; an aliases value's keys are
// replaced.
func (database *Database) backfillNameMatchKeyBatch(ctx context.Context, phase nameMatchKeyPhase, after string,
	batch int) (string, int, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, fmt.Errorf("begin name match key backfill: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	query := `SELECT id,name FROM catalog_entities WHERE id>? ORDER BY id LIMIT ?`
	if phase.keys != "" {
		query = `SELECT id,value_json FROM ` + phase.table + ` WHERE field_name='aliases' AND id>? ORDER BY id LIMIT ?`
	}
	rows, err := tx.QueryContext(ctx, database.bind(query), after, batch)
	if err != nil {
		return "", 0, fmt.Errorf("list %s to key: %w", phase.name, err)
	}
	type row struct{ id, text string }
	page := []row{}
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.text); err != nil {
			_ = rows.Close()
			return "", 0, fmt.Errorf("scan %s to key: %w", phase.name, err)
		}
		page = append(page, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", 0, fmt.Errorf("iterate %s to key: %w", phase.name, err)
	}
	_ = rows.Close()
	if nameMatchKeyPageRead != nil {
		nameMatchKeyPageRead(phase.name)
	}
	for _, item := range page {
		if phase.keys == "" {
			// The name was read without a lock; a rename committed since
			// has already written its own key, so the old name's key must
			// not replace it.
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entities SET match_key=? WHERE id=? AND name=?`),
				namekey.Key(item.text), item.id, item.text); err != nil {
				return "", 0, fmt.Errorf("key entity: %w", err)
			}
			continue
		}
		// Aliases claims and overrides are never edited in place (a change is
		// a new row), so their keys cannot race with an edit.
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM `+phase.keys+` WHERE `+phase.column+`=?`),
			item.id); err != nil {
			return "", 0, fmt.Errorf("clear aka match keys: %w", err)
		}
		if err := database.recordAKAMatchKeysTx(ctx, tx, phase.keys, phase.column, item.id, "aliases", item.text); err != nil {
			return "", 0, err
		}
	}
	last := after
	if len(page) > 0 {
		last = page[len(page)-1].id
		if err := database.writeNameMatchKeySettingTx(ctx, tx, nameMatchKeyCursorSetting(phase.name),
			namekey.Version+"|"+last); err != nil {
			return "", 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", 0, fmt.Errorf("commit name match key backfill: %w", err)
	}
	return last, len(page), nil
}
