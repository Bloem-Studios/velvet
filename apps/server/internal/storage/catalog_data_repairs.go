package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A catalog data repair is a data change a migration asks for but does not
// make: the migration changes the schema and records the repair as pending
// (a catalog_data_repairs row), and the repair runs after startup in
// committed batches, each advancing the row's cursor, until it marks itself
// complete. Startup never waits for one, a restart resumes from the
// cursor, and a completed repair reads one row and does nothing. It follows
// scene link source inference.

// catalogDataRepairsTableSQL creates the repairs' state table.
const catalogDataRepairsTableSQL = `CREATE TABLE IF NOT EXISTS catalog_data_repairs (
	id VARCHAR(64) PRIMARY KEY,
	cursor_value VARCHAR(255) NOT NULL DEFAULT '',
	completed_at VARCHAR(35) NOT NULL DEFAULT '',
	updated_at VARCHAR(35) NOT NULL
)`

// pendingCatalogDataRepairSQL records repair id as pending from the start.
// A row already there is kept, so a replayed migration does not restart a
// repair that is under way.
func pendingCatalogDataRepairSQL(id string) string {
	return `INSERT INTO catalog_data_repairs (id, cursor_value, completed_at, updated_at)
		VALUES ('` + id + `', '', '', '1970-01-01T00:00:00Z') ON CONFLICT (id) DO NOTHING`
}

// A batch's transaction is not interrupted when the server stops: a
// transaction cancelled mid-write is rolled back on another goroutine, which
// can still hold its row locks after the server's Close returns (see
// beginSceneTitleTx). Its work is bounded instead, so a batch blocked on a
// lock or a slow statement ends, rolls back and keeps the cursor, and
// shutdown waits for at most one bounded batch: getting a connection, every
// statement of the batch by one deadline, and each lock wait and statement.
// The studio mark passes bound each studio the same way (beginBoundedTx).
var (
	catalogDataRepairAcquireTimeout   = 30 * time.Second
	catalogDataRepairBatchDeadline    = 45 * time.Second
	catalogDataRepairLockTimeout      = 10 * time.Second
	catalogDataRepairStatementTimeout = 30 * time.Second
)

// catalogDataRepairBatch is one batch of a repair: its transaction, the
// bounded context its statements run with, and the repair's cursor and
// state, read under the lock of the repair's row.
type catalogDataRepairBatch struct {
	tx      *sql.Tx
	work    context.Context
	cursor  string
	pending bool
	release func()
}

// beginBoundedTx begins a transaction for one bounded unit of background
// work (what names it in errors). It gets a connection within
// catalogDataRepairAcquireTimeout, or sooner if ctx ends; the transaction is
// not interrupted when ctx ends (see beginSceneTitleTx); its statements run
// with work, which ends at catalogDataRepairBatchDeadline whatever ctx does;
// and its lock waits and statements are bounded by SET LOCAL lock_timeout and
// statement_timeout. A unit that runs out fails and rolls back. release rolls
// back unless the unit committed and returns the connection; call it once the
// unit ends.
func (database *Database) beginBoundedTx(ctx context.Context, what string,
	options *sql.TxOptions) (*sql.Tx, context.Context, func(), error) {
	acquire, cancelAcquire := context.WithTimeout(ctx, catalogDataRepairAcquireTimeout)
	defer cancelAcquire()
	conn, err := database.sql.Conn(acquire)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("get connection for %s: %w", what, err)
	}
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), options)
	if err != nil {
		_ = conn.Close()
		return nil, nil, nil, fmt.Errorf("begin %s: %w", what, err)
	}
	work, cancelWork := boundedWork(ctx)
	release := func() {
		_ = tx.Rollback()
		_ = conn.Close()
		cancelWork()
	}
	for _, statement := range []string{
		fmt.Sprintf("SET LOCAL lock_timeout = %d", catalogDataRepairLockTimeout.Milliseconds()),
		fmt.Sprintf("SET LOCAL statement_timeout = %d", catalogDataRepairStatementTimeout.Milliseconds()),
	} {
		if _, err := tx.ExecContext(work, statement); err != nil {
			release()
			return nil, nil, nil, fmt.Errorf("bound %s: %w", what, err)
		}
	}
	return tx, work, release, nil
}

// boundedWork is the context of one bounded unit of background work outside
// a transaction (a single statement, or a call that makes its own short
// transaction): it does not end when ctx ends, so a write is never cut off by
// a stop, and it ends at catalogDataRepairBatchDeadline, so a stop waits for
// at most that.
func boundedWork(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), catalogDataRepairBatchDeadline)
}

// beginCatalogDataRepairBatch begins a batch of repair id, a bounded unit of
// work (beginBoundedTx). It locks the repair's row before reading the cursor
// (FOR UPDATE), so a second worker of the same repair, from a second server
// or an overlapping tick, waits for this batch and reads the cursor it
// commits, never moving it backward. release rolls back unless the batch
// committed and returns the connection; call it once the batch ends.
func (database *Database) beginCatalogDataRepairBatch(ctx context.Context, id string) (*catalogDataRepairBatch,
	error) {
	tx, work, release, err := database.beginBoundedTx(ctx, "catalog data repair "+id,
		database.artworkTransactionOptions())
	if err != nil {
		return nil, err
	}
	batch := &catalogDataRepairBatch{tx: tx, work: work, release: release}
	var completed string
	err = tx.QueryRowContext(work, database.bind(`SELECT cursor_value, completed_at FROM catalog_data_repairs
		WHERE id=? FOR UPDATE`), id).Scan(&batch.cursor, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		// Never asked for, which reads as complete.
		return batch, nil
	}
	if err != nil {
		batch.release()
		return nil, fmt.Errorf("lock catalog data repair %s: %w", id, err)
	}
	batch.pending = strings.TrimSpace(completed) == ""
	return batch, nil
}

// catalogDataRepairState answers the repair's cursor and whether it is still
// pending, without its lock. A repair with no row was never asked for, which
// reads as complete.
func (database *Database) catalogDataRepairState(ctx context.Context, query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (string, bool, error) {
	var cursor, completed string
	err := query.QueryRowContext(ctx, database.bind(`SELECT cursor_value, completed_at FROM catalog_data_repairs
		WHERE id=?`), id).Scan(&cursor, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read catalog data repair %s: %w", id, err)
	}
	return cursor, strings.TrimSpace(completed) == "", nil
}

// CatalogDataRepairComplete reports whether repair id has finished, or was
// never asked for.
func (database *Database) CatalogDataRepairComplete(ctx context.Context, id string) (bool, error) {
	_, pending, err := database.catalogDataRepairState(ctx, database.sql, id)
	return !pending, err
}

// advance records the repair's cursor in the batch's transaction, so the
// cursor and the batch commit together.
func (batch *catalogDataRepairBatch) advance(database *Database, id, cursor string) error {
	if _, err := batch.tx.ExecContext(batch.work, database.bind(`UPDATE catalog_data_repairs
		SET cursor_value=?, updated_at=? WHERE id=?`), cursor, formatTime(time.Now().UTC()), id); err != nil {
		return fmt.Errorf("advance catalog data repair %s: %w", id, err)
	}
	return nil
}

// complete marks the repair finished in the batch's transaction.
func (batch *catalogDataRepairBatch) complete(database *Database, id string) error {
	now := formatTime(time.Now().UTC())
	if _, err := batch.tx.ExecContext(batch.work, database.bind(`UPDATE catalog_data_repairs SET completed_at=?,
		updated_at=? WHERE id=?`), now, now, id); err != nil {
		return fmt.Errorf("complete catalog data repair %s: %w", id, err)
	}
	return nil
}

// commit commits the batch. Commit takes no context and always runs to its
// end.
func (batch *catalogDataRepairBatch) commit(id string) error {
	if err := batch.tx.Commit(); err != nil {
		return fmt.Errorf("commit catalog data repair %s: %w", id, err)
	}
	return nil
}

// runCatalogDataRepair runs batch until it reports done or ctx ends, pausing
// between batches so other writers can take the rows a batch locked. ctx is
// checked between batches; a batch is bounded by its own deadline and
// timeouts (beginCatalogDataRepairBatch), so a stop waits for at most one.
// A batch that fails, a timeout included, rolled back and left the cursor
// where it was, so the next run resumes there.
func runCatalogDataRepair(ctx context.Context, pause time.Duration,
	batch func(context.Context) (bool, error)) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done, err := batch(ctx)
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}
