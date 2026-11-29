package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// Provider scene title reconciliation. Every claim write
// publishes its scene's title under the current rule (sceneTitleChooser).
// Scenes whose claims were written under an earlier rule, or before titles
// were published at all, are published again once by
// ReconcileUntouchedSceneProviderTitles, in the background and in committed
// batches, so startup never waits for it.

// sceneTitleRuleVersion names the title publication rule. 1 chooses one
// spelling among claims with the same name match key. The backfill runs again
// whenever this or namekey.Version changes.
const sceneTitleRuleVersion = "1"

// sceneTitleReconciliationVersion is the rule and match key version a
// finished pass records.
func sceneTitleReconciliationVersion() string {
	return sceneTitleRuleVersion + "." + namekey.Version
}

// sceneTitlesReadySetting records the version the last finished pass ran
// under; sceneTitlesCursorSetting is a running pass's version and the last
// scene id it committed.
const (
	sceneTitlesReadySetting  = "scene_titles.provider_titles_ready"
	sceneTitlesCursorSetting = "scene_titles.provider_titles_cursor"
)

// sceneTitleBatch is how many scenes one reconciliation transaction pages.
const sceneTitleBatch = 200

// sceneTitleClaimBudget bounds the stored title claim rows one batch
// publishes from, so scenes with a long observation history make a batch
// smaller rather than longer. A scene with more title claims than the whole
// budget is skipped by the pass (see reconcileSceneTitleBatch); every other
// batch takes at least one scene.
var sceneTitleClaimBudget = 5_000

// sceneTitlePause is the pause between batches, which lets other writers
// take the rows a batch locked.
var sceneTitlePause = 20 * time.Millisecond

// A batch's transaction is not interrupted when the server stops (see
// beginSceneTitleTx), so its work is bounded instead: getting a connection;
// every statement of the batch by one execution deadline; and each lock wait
// and each statement. Commit and rollback take no context and always run to
// their end before the batch returns.
var (
	sceneTitleAcquireTimeout   = 30 * time.Second
	sceneTitleBatchDeadline    = 2 * time.Minute
	sceneTitleLockTimeout      = 10 * time.Second
	sceneTitleStatementTimeout = 60 * time.Second
)

// SceneTitleReconciliation is what one provider scene title pass did.
type SceneTitleReconciliation struct {
	// Changed counts the scene titles the pass rewrote.
	Changed int
	// Skipped counts the scenes the pass left alone because their title
	// claims exceed one batch's claim budget; each is published again at its
	// next provider claim write.
	Skipped int
}

// sceneTitleBatchCommitted, when set by a test, hears each committed batch:
// the cursor it started after, the last scene id it covered, and how many
// scene titles it changed.
var sceneTitleBatchCommitted func(from, to string, changed int)

// sceneTitlePassStarted, when set, runs as a pass starts, before anything
// else; see HoldSceneTitleReconciliationForTest.
var sceneTitlePassStarted func()

// HoldSceneTitleReconciliationForTest runs hook at the start of every
// provider scene title pass until the test ends, so a test can hold a pass
// and see whether its caller waits for it. Production code never calls it.
// Tests that call it must not run in parallel.
func HoldSceneTitleReconciliationForTest(t interface{ Cleanup(func()) }, hook func()) {
	previous := sceneTitlePassStarted
	sceneTitlePassStarted = hook
	t.Cleanup(func() { sceneTitlePassStarted = previous })
}

// ReconcileUntouchedSceneProviderTitles publishes the provider title of every
// untouched scene under the current rule, walking scenes by id in batches of
// at most batch scenes (sceneTitleBatch when batch < 1) and
// sceneTitleClaimBudget title claims. A scene an operator edited is never
// changed, and a scene whose title is already right is not written. A scene
// with more title claims than the budget is skipped and counted: reading it
// could take longer than a batch may, and its next provider claim write
// publishes its title anyway.
//
// Each batch is one short transaction that also records how far it got, so
// an interrupted pass, even across a restart, resumes after the last
// committed batch; a cancelled context stops it between batches, and a batch
// in progress ends within its bounded work. A finished pass records its
// version and later calls return at once until the rule changes.
func (database *Database) ReconcileUntouchedSceneProviderTitles(ctx context.Context,
	batch int) (SceneTitleReconciliation, error) {
	if sceneTitlePassStarted != nil {
		sceneTitlePassStarted()
	}
	if batch < 1 {
		batch = sceneTitleBatch
	}
	var result SceneTitleReconciliation
	version := sceneTitleReconciliationVersion()
	ready, _, err := database.ServerSetting(ctx, sceneTitlesReadySetting)
	if err != nil {
		return result, fmt.Errorf("read scene title reconciliation state: %w", err)
	}
	if ready == version {
		return result, nil
	}
	after := ""
	cursor, _, err := database.ServerSetting(ctx, sceneTitlesCursorSetting)
	if err != nil {
		return result, fmt.Errorf("read scene title reconciliation cursor: %w", err)
	}
	if cursorVersion, last, found := strings.Cut(cursor, "|"); found && cursorVersion == version {
		after = last
	}
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		next, more, done, err := database.reconcileSceneTitleBatch(ctx, version, after, batch)
		if err != nil {
			return result, err
		}
		result.Changed += done.Changed
		result.Skipped += done.Skipped
		if sceneTitleBatchCommitted != nil && next != after {
			sceneTitleBatchCommitted(after, next, done.Changed)
		}
		if !more {
			break
		}
		after = next
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(sceneTitlePause):
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	tx, work, release, err := database.beginSceneTitleTx(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	if err := database.writeSceneTitleSettingTx(work, tx, sceneTitlesReadySetting, version); err != nil {
		return result, err
	}
	if _, err := tx.ExecContext(work, database.bind(`DELETE FROM server_settings WHERE key=?`),
		sceneTitlesCursorSetting); err != nil {
		return result, fmt.Errorf("clear scene title reconciliation cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit scene title reconciliation completion: %w", err)
	}
	return result, nil
}

// beginSceneTitleTx gets a connection, giving up after
// sceneTitleAcquireTimeout or when ctx is cancelled, and begins a transaction
// on it that cancelling ctx does not interrupt: a transaction cancelled
// mid-write is rolled back on another goroutine, which can still hold its
// row locks after the server's Close returns. Its statements run with work,
// which ends at sceneTitleBatchDeadline whatever ctx does, so a statement
// past the deadline is interrupted and fails without ending the transaction;
// the transaction's lock waits and statements are bounded too. release rolls back unless committed and returns the
// connection, both before it returns.
func (database *Database) beginSceneTitleTx(ctx context.Context) (*sql.Tx, context.Context, func(), error) {
	acquire, cancelAcquire := context.WithTimeout(ctx, sceneTitleAcquireTimeout)
	defer cancelAcquire()
	conn, err := database.sql.Conn(acquire)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get connection for scene title reconciliation: %w", err)
	}
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		_ = conn.Close()
		return nil, nil, nil, fmt.Errorf("begin scene title reconciliation: %w", err)
	}
	work, cancelWork := context.WithTimeout(context.WithoutCancel(ctx), sceneTitleBatchDeadline)
	release := func() {
		_ = tx.Rollback()
		_ = conn.Close()
		cancelWork()
	}
	for _, statement := range []string{
		fmt.Sprintf("SET LOCAL lock_timeout = %d", sceneTitleLockTimeout.Milliseconds()),
		fmt.Sprintf("SET LOCAL statement_timeout = %d", sceneTitleStatementTimeout.Milliseconds()),
	} {
		if _, err := tx.ExecContext(work, statement); err != nil {
			release()
			return nil, nil, nil, fmt.Errorf("bound scene title reconciliation: %w", err)
		}
	}
	return tx, work, release, nil
}

// reconcileSceneTitleBatch publishes the titles of the untouched,
// provider-titled scenes among the scenes after the id after, and records how
// far it got. It covers up to batch scenes, fewer when their title claims
// exceed sceneTitleClaimBudget, and skips a scene whose claims alone exceed
// it. It returns the last scene id covered, whether scenes may remain, and
// what it did. Before writing it takes the identity locks of the candidates'
// libraries, the lock every path that republishes a title takes first, so it
// never publishes a title from claims older than a concurrent apply's, and
// never holds a scene row an apply waits for while it waits for that apply's
// library.
func (database *Database) reconcileSceneTitleBatch(ctx context.Context, version, after string,
	batch int) (string, bool, SceneTitleReconciliation, error) {
	var done SceneTitleReconciliation
	tx, work, release, err := database.beginSceneTitleTx(ctx)
	if err != nil {
		return "", false, done, err
	}
	defer release()
	page, err := database.sceneIDsTx(work, tx, `SELECT id FROM scenes WHERE id>? ORDER BY id LIMIT ?`, after, batch)
	if err != nil {
		return "", false, done, fmt.Errorf("page scenes for title reconciliation: %w", err)
	}
	if len(page) == 0 {
		return after, false, done, nil
	}
	more := len(page) == batch
	listed, err := database.sceneTitleCandidatesTx(work, tx, page)
	if err != nil {
		return "", false, done, err
	}
	candidates := make([]sceneTitleCandidate, 0, len(listed))
	for _, candidate := range listed {
		if candidate.claims > sceneTitleClaimBudget {
			done.Skipped++
			continue
		}
		candidates = append(candidates, candidate)
	}
	if index := sceneTitleBudgetCut(candidates); index < len(candidates) {
		// Stop before the first candidate past the budget; the scenes before
		// it, including any skipped ones, are covered.
		cut := slices.Index(page, candidates[index].id)
		for _, candidate := range listed {
			if candidate.claims > sceneTitleClaimBudget && slices.Index(page, candidate.id) > cut {
				done.Skipped--
			}
		}
		page = page[:cut]
		candidates, more = candidates[:index], true
	}
	if len(candidates) > 0 {
		ids := make([]string, len(candidates))
		for index, candidate := range candidates {
			ids[index] = candidate.id
		}
		if err := database.lockSceneLibrariesTx(work, tx, ids, false); err != nil {
			return "", false, done, err
		}
		for _, sceneID := range ids {
			published, err := database.publishSceneProviderTitleTx(work, tx, sceneID)
			if err != nil {
				return "", false, done, err
			}
			if published {
				done.Changed++
			}
		}
	}
	last := page[len(page)-1]
	if err := database.writeSceneTitleSettingTx(work, tx, sceneTitlesCursorSetting, version+"|"+last); err != nil {
		return "", false, done, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, done, fmt.Errorf("commit scene title reconciliation: %w", err)
	}
	return last, more, done, nil
}

// sceneTitleCandidate is an untouched scene with title claims.
type sceneTitleCandidate struct {
	id     string
	claims int
}

// sceneTitleCandidatesTx lists the untouched scenes of page with stored title
// claims, in id order, with an index-covered count of those claims capped at
// one past the budget: more than that only means the scene is skipped, and
// the cap bounds the work of each row.
func (database *Database) sceneTitleCandidatesTx(ctx context.Context, tx *sql.Tx,
	page []string) ([]sceneTitleCandidate, error) {
	candidates := []sceneTitleCandidate{}
	args := append([]any{sceneTitleClaimBudget + 1}, stringArgs(page)...)
	err := database.eachRowTx(ctx, tx, `SELECT s.id,(SELECT COUNT(*) FROM (SELECT 1
		FROM scene_provider_metadata_claims c WHERE c.scene_id=s.id AND c.field_name='title' LIMIT ?) capped)
		FROM scenes s WHERE s.id IN (`+placeholders(len(page))+`) AND s.created_at=s.updated_at ORDER BY s.id`,
		args, func(rows *sql.Rows) (bool, error) {
			var candidate sceneTitleCandidate
			if err := rows.Scan(&candidate.id, &candidate.claims); err != nil {
				return false, err
			}
			if candidate.claims > 0 {
				candidates = append(candidates, candidate)
			}
			return true, nil
		})
	if err != nil {
		return nil, fmt.Errorf("list provider-titled scenes: %w", err)
	}
	return candidates, nil
}

// eachRowTx runs query in tx and calls scan for each row until scan returns
// false or an error. PostgreSQL honours ctx while rows are read, so the
// background title pass's statements stop at its batch deadline.
func (database *Database) eachRowTx(ctx context.Context, tx *sql.Tx, query string, args []any,
	scan func(*sql.Rows) (bool, error)) error {
	rows, err := tx.QueryContext(ctx, database.bind(query), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		more, err := scan(rows)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

// sceneTitleBudgetCut is the index of the first candidate past the claim
// budget, or len(candidates) when all fit. The first candidate always fits.
func sceneTitleBudgetCut(candidates []sceneTitleCandidate) int {
	total := 0
	for index, candidate := range candidates {
		total += candidate.claims
		if index > 0 && total > sceneTitleClaimBudget {
			return index
		}
	}
	return len(candidates)
}

// sceneIDsTx reads one column of ids as the title pass reads (bounded).
func (database *Database) sceneIDsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	ids := []string{}
	err := database.eachRowTx(ctx, tx, query, args, func(rows *sql.Rows) (bool, error) {
		var id string
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		ids = append(ids, id)
		return true, nil
	})
	return ids, err
}

func (database *Database) writeSceneTitleSettingTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		key, value, formatTime(database.claimResolutionNow())); err != nil {
		return fmt.Errorf("record scene title reconciliation progress: %w", err)
	}
	return nil
}
