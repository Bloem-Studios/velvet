package storage

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
)

// RequestQueries tracks the active PostgreSQL backends of one API request.
// It retains only process IDs, including when those connections are reused.
type RequestQueries struct {
	mu     sync.Mutex
	active map[uint32]*activeRequestQuery
}

type requestQueriesKey struct{}
type activeRequestQueryKey struct{}
type activeRequestQuery struct{ pid uint32 }

func TrackRequestQueries(ctx context.Context) (context.Context, *RequestQueries) {
	queries := &RequestQueries{}
	return context.WithValue(ctx, requestQueriesKey{}, queries), queries
}

type requestQueryTracer struct{}

func (requestQueryTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	queries, ok := ctx.Value(requestQueriesKey{}).(*RequestQueries)
	if !ok {
		return ctx
	}
	active := &activeRequestQuery{pid: conn.PgConn().PID()}
	queries.mu.Lock()
	if queries.active == nil {
		queries.active = make(map[uint32]*activeRequestQuery)
	}
	queries.active[active.pid] = active
	queries.mu.Unlock()
	return context.WithValue(ctx, activeRequestQueryKey{}, active)
}

func (requestQueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if active, ok := ctx.Value(activeRequestQueryKey{}).(*activeRequestQuery); ok {
		queries := ctx.Value(requestQueriesKey{}).(*RequestQueries)
		queries.mu.Lock()
		delete(queries.active, active.pid)
		queries.mu.Unlock()
	}
}

type QueryBlocker struct {
	// Ordinal identifies the blocker only within this snapshot.
	Ordinal     int    `json:"ordinal"`
	Fingerprint string `json:"query_fingerprint,omitempty"`
	Command     string `json:"query_command,omitempty"`
}

type RequestWait struct {
	Type        string         `json:"wait_event_type,omitempty"`
	Event       string         `json:"wait_event,omitempty"`
	Fingerprint string         `json:"query_fingerprint,omitempty"`
	Command     string         `json:"query_command,omitempty"`
	Blockers    []QueryBlocker `json:"blockers,omitempty"`
}

// This projection returns a fixed SQL command vocabulary when PostgreSQL
// cannot supply a fingerprint (for example for a utility command). No query
// text, bind values, object names, or connection metadata leave PostgreSQL.
const activityCommand = `COALESCE(substring(upper(ltrim(%s.query)) FROM
	'^(SELECT|INSERT|UPDATE|DELETE|WITH|MERGE|ALTER|CREATE|DROP|LOCK|BEGIN|COMMIT|ROLLBACK|COPY|VACUUM|ANALYZE|TRUNCATE)(?:[[:space:]]|$)'), '')`

func (database *Database) SampleRequestWaits(ctx context.Context, queries *RequestQueries) ([]RequestWait, error) {
	queries.mu.Lock()
	pids := make([]uint32, 0, len(queries.active))
	active := make(map[uint32]*activeRequestQuery, len(queries.active))
	for pid, query := range queries.active {
		active[pid] = query
		pids = append(pids, pid)
	}
	queries.mu.Unlock()
	waits := []RequestWait{}
	if len(pids) == 0 {
		return waits, nil
	}
	rows, err := database.diagnostics.QueryContext(ctx, requestWaitSQL, pids, requestFingerprintSalt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pidIndex := make(map[uint32]int)
	blockerOrdinals := make(map[int32]int)
	for rows.Next() {
		var pid uint32
		var blockerPID int32
		var wait RequestWait
		var blocker QueryBlocker
		if err := rows.Scan(&pid, &wait.Type, &wait.Event, &wait.Fingerprint, &wait.Command,
			&blockerPID, &blocker.Fingerprint, &blocker.Command); err != nil {
			return nil, err
		}
		queries.mu.Lock()
		stillActive := queries.active[pid] == active[pid]
		queries.mu.Unlock()
		if !stillActive {
			continue
		}
		index, exists := pidIndex[pid]
		if !exists {
			index = len(waits)
			pidIndex[pid] = index
			waits = append(waits, wait)
		}
		if blockerPID != -1 {
			ordinal, known := blockerOrdinals[blockerPID]
			if !known {
				ordinal = len(blockerOrdinals) + 1
				blockerOrdinals[blockerPID] = ordinal
			}
			blocker.Ordinal = ordinal
			waits[index].Blockers = append(waits[index].Blockers, blocker)
		}
	}
	return waits, rows.Err()
}

// An early lock may block parsing before compute_query_id has a value.
// Use a process-salted digest of the displayed statement in that case, so
// literal values cannot be inferred from a log by guessing their hashes.
var requestFingerprintSalt = rand.Text()

const activityFingerprint = `COALESCE(%[1]s.query_id::text,
	'text:' || encode(sha256(convert_to($2::text || %[1]s.query, 'UTF8')), 'hex'), '')`

var requestWaitSQL = fmt.Sprintf(`SELECT a.pid, COALESCE(a.wait_event_type, ''), COALESCE(a.wait_event, ''),
	%s, %s, COALESCE(b.pid, -1), %s, %s
	FROM pg_stat_activity a
	LEFT JOIN LATERAL (SELECT DISTINCT pid FROM unnest(pg_blocking_pids(a.pid)) AS blocked(pid)
		ORDER BY pid LIMIT 8) b ON a.wait_event_type = 'Lock'
	LEFT JOIN pg_stat_activity q ON q.pid = b.pid
	WHERE a.pid = ANY($1::integer[]) AND a.state = 'active'
	ORDER BY a.pid, b.pid`, fmt.Sprintf(activityFingerprint, "a"), fmt.Sprintf(activityCommand, "a"),
	fmt.Sprintf(activityFingerprint, "q"), fmt.Sprintf(activityCommand, "q"))
