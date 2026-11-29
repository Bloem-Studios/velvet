package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The VR re-evaluation queue. Every change that can move a
// presentation's VR decision without being a VR layout writer (a tag edit,
// Auto Tag, a tag merge or unmerge, a provider repointing its links, a scene
// combine, a scan, an inspection) queues the scene in its own transaction.
// ReevaluateQueuedVRScenes re-evaluates queued scenes after the change
// commits, in bounded batches with their own transactions, against everything
// that committed by then. A queued layout change lands on the drain's next
// pass, about every five seconds.
//
// The queue is append-only: each request is its own row, numbered by a
// sequence (seq) in the order it was queued, and queuing never updates or
// locks an existing row, so an enqueuer never
// waits on the drain or on another enqueuer, whatever order it queues scenes
// in. (A unique "one pending request per scene" row would make an enqueuer
// wait for a drain that holds or deletes that row while the enqueuer holds
// rows the drain needs, such as the catalog event sequence.) A request only
// says "decide this scene again": what changed (new bytes included) is read
// from the scene itself when the drain decides, so duplicate requests carry
// nothing and are compacted away in committed steps. One drain pass at a
// time runs (a session VR layout lock held from compaction to commit), and it
// removes the requests of the scenes it decides in the transaction that
// decides them, so a request that commits while a pass is open stays queued
// for the next pass and is never lost.
//
// The queue's foreign key to scenes takes a key-share row lock on each queued
// scene until the queuing transaction commits. PostgreSQL records row locks in
// the rows themselves, not in the shared lock table, so a tag merge that
// queues many thousands of scenes does not approach the lock table limit, and
// a deleted scene drops its requests.

// queueVRReevaluationTx queues scenes for re-evaluation.
func (database *Database) queueVRReevaluationTx(ctx context.Context, tx *sql.Tx, sceneIDs []string) error {
	if len(sceneIDs) == 0 {
		return nil
	}
	now := formatTime(time.Now().UTC())
	ids := slices.Clone(sceneIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(len(ids), start+500)]
		arguments := []any{now}
		for _, id := range batch {
			arguments = append(arguments, id)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO vr_reevaluation_queue
			(scene_id, library_id, queued_at)
			SELECT id, library_id, ? FROM scenes WHERE id IN (`+placeholderList(len(batch))+`)
			ORDER BY id`),
			arguments...); err != nil {
			return fmt.Errorf("queue vr re-evaluation: %w", err)
		}
	}
	if vrQueueAfterInsert != nil {
		vrQueueAfterInsert(ids)
	}
	return nil
}

// vrQueueAfterInsert, when set by a test, runs inside the queuing
// transaction after it queued scenes.
var vrQueueAfterInsert func(sceneIDs []string)

// queueVRReevaluationForEntitiesTx queues every scene linked to any of
// entityIDs that is a tag, in one statement.
func (database *Database) queueVRReevaluationForEntitiesTx(ctx context.Context, tx *sql.Tx, entityIDs ...string) error {
	if len(entityIDs) == 0 {
		return nil
	}
	arguments := []any{formatTime(time.Now().UTC()), CatalogEntityTag}
	for _, id := range entityIDs {
		arguments = append(arguments, id)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO vr_reevaluation_queue
		(scene_id, library_id, queued_at)
		SELECT DISTINCT relationship.scene_id, scene.library_id, ?
		FROM scene_entity_relationships relationship
		JOIN catalog_entities entity ON entity.id = relationship.entity_id AND entity.kind = ?
		JOIN scenes scene ON scene.id = relationship.scene_id
		WHERE relationship.entity_id IN (`+placeholderList(len(entityIDs))+`)`), arguments...); err != nil {
		return fmt.Errorf("queue vr re-evaluation for tags: %w", err)
	}
	return nil
}

// queueVRReevaluationIfTagsTx queues sceneIDs when any of entityIDs is a tag.
func (database *Database) queueVRReevaluationIfTagsTx(ctx context.Context, tx *sql.Tx, sceneIDs []string,
	entityIDs ...string) error {
	if len(sceneIDs) == 0 || len(entityIDs) == 0 {
		return nil
	}
	arguments := []any{CatalogEntityTag}
	for _, id := range entityIDs {
		arguments = append(arguments, id)
	}
	var tags int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_entities WHERE kind = ?
		AND id IN (`+placeholderList(len(entityIDs))+`)`), arguments...).Scan(&tags); err != nil {
		return fmt.Errorf("check re-pointed tags: %w", err)
	}
	if tags == 0 {
		return nil
	}
	return database.queueVRReevaluationTx(ctx, tx, sceneIDs)
}

// MaxVRReevaluationBatch bounds the scenes one re-evaluation transaction
// takes.
const MaxVRReevaluationBatch = 100

// vrQueueHeadRows bounds the queue rows a drain reads to pick its scenes,
// and vrQueueCompactChunk the duplicate requests one committed compaction
// step removes, so no step's work grows with the queue. A pass whose oldest
// request waited vrDrainAgeLimit waits up to two seconds for the VR layout
// lock instead of yielding at once, so writers that keep it busy cannot
// postpone the queue for ever.
var (
	vrQueueHeadRows     = 1000
	vrQueueCompactChunk = 10000
	vrDrainAgeLimit     = 2 * time.Minute
)

// vrDrainAfterSelect, when set by a test, runs after a drain took its queue
// rows and before it locks their presentations.
var vrDrainAfterSelect func()

// ReevaluateQueuedVRScenes runs one drain pass: it re-evaluates up to limit
// queued scenes, oldest first, and returns how many scenes it decided. The
// pass is exclusive from start to end: it holds the VR layout lock for the
// session it runs on, from before it compacts until after it commits, so no
// other drain, apply, or administrator runs meanwhile; when another holds the
// lock the pass yields at once and decides nothing (after vrDrainAgeLimit it
// waits up to two seconds first, and still yields if it times out). It picks
// the scenes from a bounded read of the queue's head (an index scan), then
// compacts each scene's duplicate requests in committed steps that keep the
// newest request at the scene's oldest queue position, so a scene queued a
// hundred thousand times costs a few bounded statements whose progress
// survives a cut-off. It then decides the scenes in one transaction: it
// removes the scenes' requests in one statement, locks every scanner-managed
// presentation of the batch in id order, and reads media and tags and decides
// under those locks; it also brings the scenes' rendition labels up to date.
// On PostgreSQL a row lock it cannot get within two seconds fails the batch.
// A batch that fails for any reason, cancellation included, moves its scenes
// to the back of the queue, so one scene that cannot finish never holds up the
// others.
func (database *Database) ReevaluateQueuedVRScenes(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > MaxVRReevaluationBatch {
		limit = MaxVRReevaluationBatch
	}
	conn, err := database.sql.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("open vr re-evaluation connection: %w", err)
	}
	defer conn.Close()
	acquired, release, err := database.lockVRDrainPass(ctx, conn)
	if err != nil || !acquired {
		return 0, err
	}
	defer func() {
		// A panic still releases the session lock before the connection
		// goes back to the pool.
		release()
		if recovered := recover(); recovered != nil {
			panic(recovered)
		}
	}()
	libraryOf, sceneIDs, err := database.queuedVRHeadScenes(ctx, conn, limit)
	if err != nil || len(sceneIDs) == 0 {
		return 0, err
	}
	if err := database.compactQueuedVRScenes(ctx, conn, sceneIDs); err != nil {
		return 0, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin vr re-evaluation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return 0, fmt.Errorf("bound vr re-evaluation lock wait: %w", err)
	}
	fail := func(err error) (int, error) {
		_ = tx.Rollback()
		database.deferQueuedVRScenes(sceneIDs)
		return 0, err
	}
	arguments := make([]any, 0, len(sceneIDs))
	for _, id := range sceneIDs {
		arguments = append(arguments, id)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM vr_reevaluation_queue
		WHERE scene_id IN (`+placeholderList(len(sceneIDs))+`)`), arguments...); err != nil {
		return fail(fmt.Errorf("remove re-evaluated vr scenes: %w", err))
	}
	if vrDrainAfterSelect != nil {
		vrDrainAfterSelect()
	}
	if err := database.lockScenePresentationsTx(ctx, tx, sceneIDs); err != nil {
		return fail(err)
	}
	byLibrary := map[string][]string{}
	for _, sceneID := range sceneIDs {
		byLibrary[libraryOf[sceneID]] = append(byLibrary[libraryOf[sceneID]], sceneID)
	}
	libraries := make([]string, 0, len(byLibrary))
	for libraryID := range byLibrary {
		libraries = append(libraries, libraryID)
	}
	slices.Sort(libraries)
	applied := 0
	for _, libraryID := range libraries {
		changed, err := database.reevaluateVRScenesTx(ctx, tx, libraryID, byLibrary[libraryID])
		if err != nil {
			return fail(err)
		}
		applied += changed
	}
	if applied > 0 {
		if err := database.enqueueVRCatalogChangeTx(ctx, tx); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(fmt.Errorf("commit vr re-evaluation: %w", err))
	}
	return len(sceneIDs), nil
}

// vrDrainPassBeforeLock, when set by a test, runs when a drain pass is about
// to take the VR layout lock, and vrDrainPassAfterGrant right after the lock
// may have been granted; an error it returns fails the pass.
var (
	vrDrainPassBeforeLock func()
	vrDrainPassAfterGrant func(conn *sql.Conn) error
)

// vrDrainAgedWait is how long a pass whose oldest request has aged waits for
// the VR layout lock.
var vrDrainAgedWait = 2 * time.Second

// lockVRDrainPass takes the VR layout lock for conn's session, so it spans
// the pass's committed compaction steps and its deciding transaction; the
// writers take the same lock per transaction and wait for the pass. It
// reports whether it got the lock, and returns the function that releases
// it. Every attempt is a standalone statement on the pinned connection, so no
// transaction can strand a granted lock; on any failure after a grant may
// have happened it releases every session lock of the connection
// (releaseVRDrainLock) before it returns.
func (database *Database) lockVRDrainPass(ctx context.Context, conn *sql.Conn) (bool, func(), error) {
	if vrDrainPassBeforeLock != nil {
		vrDrainPassBeforeLock()
	}
	release := func() { releaseVRDrainLock(conn) }
	acquired, err := tryVRLayoutSessionLock(ctx, conn)
	if err != nil {
		release()
		return false, nil, err
	}
	if !acquired {
		aged, err := database.vrQueueAged(ctx, conn)
		if err != nil || !aged {
			return false, nil, err
		}
		// The oldest request has waited long enough: try again for a bounded
		// time instead of yielding at once.
		deadline := time.Now().Add(vrDrainAgedWait)
		for !acquired {
			if !time.Now().Before(deadline) {
				return false, nil, nil
			}
			select {
			case <-ctx.Done():
				return false, nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
			if acquired, err = tryVRLayoutSessionLock(ctx, conn); err != nil {
				release()
				return false, nil, err
			}
		}
	}
	if vrDrainPassAfterGrant != nil {
		if err := vrDrainPassAfterGrant(conn); err != nil {
			release()
			return false, nil, err
		}
	}
	return true, release, nil
}

// tryVRLayoutSessionLock tries once for the VR layout lock on conn's session.
func tryVRLayoutSessionLock(ctx context.Context, conn *sql.Conn) (bool, error) {
	var acquired bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(`+strconv.Itoa(vrLayoutLockKey)+`)`).Scan(
		&acquired); err != nil {
		return false, fmt.Errorf("take vr layout lock: %w", err)
	}
	return acquired, nil
}

// releaseVRDrainLock releases every session-level advisory lock conn holds
// (however many times it was granted), and discards the connection when it
// cannot, which ends its session and so its locks.
func releaseVRDrainLock(conn *sql.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock_all()`); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

// vrQueueAged reports whether the oldest queued request waited longer than
// vrDrainAgeLimit.
func (database *Database) vrQueueAged(ctx context.Context, conn *sql.Conn) (bool, error) {
	var oldest sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT MIN(queued_at) FROM vr_reevaluation_queue`).Scan(&oldest); err != nil {
		return false, fmt.Errorf("read oldest vr re-evaluation: %w", err)
	}
	if !oldest.Valid {
		return false, nil
	}
	queuedAt, err := parseTime(oldest.String)
	if err != nil {
		return false, err
	}
	return time.Since(queuedAt) > vrDrainAgeLimit, nil
}

// lockNotAvailable reports a PostgreSQL lock wait that ran out (55P03).
func lockNotAvailable(err error) bool {
	var pgError *pgconn.PgError
	return errors.As(err, &pgError) && pgError.Code == "55P03"
}

// queuedVRHeadScenes reads at most vrQueueHeadRows rows from the head of the
// queue, in queue order (the order index), and returns up to limit distinct
// scenes with their libraries.
func (database *Database) queuedVRHeadScenes(ctx context.Context, conn *sql.Conn,
	limit int) (map[string]string, []string, error) {
	rows, err := conn.QueryContext(ctx, database.bind(`SELECT scene_id, library_id FROM vr_reevaluation_queue
		ORDER BY queued_at, seq LIMIT ?`), vrQueueHeadRows)
	if err != nil {
		return nil, nil, fmt.Errorf("list queued vr re-evaluations: %w", err)
	}
	defer rows.Close()
	libraryOf := map[string]string{}
	sceneIDs := []string{}
	for rows.Next() && len(sceneIDs) < limit {
		var sceneID, libraryID string
		if err := rows.Scan(&sceneID, &libraryID); err != nil {
			return nil, nil, fmt.Errorf("scan queued vr re-evaluation: %w", err)
		}
		if _, seen := libraryOf[sceneID]; !seen {
			libraryOf[sceneID] = libraryID
			sceneIDs = append(sceneIDs, sceneID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate queued vr re-evaluations: %w", err)
	}
	return libraryOf, sceneIDs, nil
}

// compactQueuedVRScenes keeps each scene's oldest request (the least seq,
// at the scene's oldest queue time) and removes the newer ones, at most
// vrQueueCompactChunk rows per committed statement, so the scene keeps its
// place in the queue, among requests queued at the same time too, when a
// pass stops between the steps. It runs within the drain pass's lock, so no
// other drain removes the request it keeps, and requests carry nothing but
// the scene, so one kept request stands for all of them until the deciding
// transaction removes it.
func (database *Database) compactQueuedVRScenes(ctx context.Context, conn *sql.Conn, sceneIDs []string) error {
	for _, sceneID := range sceneIDs {
		var kept sql.NullInt64
		var oldest sql.NullString
		if err := conn.QueryRowContext(ctx, database.bind(`SELECT MIN(seq), MIN(queued_at) FROM vr_reevaluation_queue
			WHERE scene_id = ?`), sceneID).Scan(&kept, &oldest); err != nil {
			return fmt.Errorf("read queued vr re-evaluations: %w", err)
		}
		if !kept.Valid {
			continue
		}
		// The first request is normally the oldest too; when clocks
		// disagree it takes the oldest time.
		if _, err := conn.ExecContext(ctx, database.bind(`UPDATE vr_reevaluation_queue SET queued_at = ?
			WHERE seq = ? AND queued_at <> ?`), oldest.String, kept.Int64, oldest.String); err != nil {
			return fmt.Errorf("keep queued vr re-evaluation position: %w", err)
		}
		for {
			result, err := conn.ExecContext(ctx, database.bind(`DELETE FROM vr_reevaluation_queue
				WHERE seq IN (SELECT seq FROM vr_reevaluation_queue WHERE scene_id = ? AND seq > ? LIMIT ?)`),
				sceneID, kept.Int64, vrQueueCompactChunk)
			if err != nil {
				return fmt.Errorf("compact queued vr re-evaluations: %w", err)
			}
			removed, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("compact queued vr re-evaluations: %w", err)
			}
			if removed < int64(vrQueueCompactChunk) {
				break
			}
		}
	}
	return nil
}

// deferQueuedVRScenes moves scenes a failed batch took to the back of the
// queue. It is best effort and bounded: the scenes stay queued either way.
func (database *Database) deferQueuedVRScenes(sceneIDs []string) {
	if len(sceneIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	arguments := []any{formatTime(time.Now().UTC())}
	for _, id := range sceneIDs {
		arguments = append(arguments, id)
	}
	_, _ = database.sql.ExecContext(ctx, database.bind(`UPDATE vr_reevaluation_queue SET queued_at = ?
		WHERE scene_id IN (`+placeholderList(len(sceneIDs))+`)`), arguments...)
}

// CountQueuedVRReevaluations counts the scenes waiting for re-evaluation.
func (database *Database) CountQueuedVRReevaluations(ctx context.Context) (int64, error) {
	var count int64
	if err := database.sql.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT scene_id) FROM vr_reevaluation_queue`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count queued vr re-evaluations: %w", err)
	}
	return count, nil
}
