package main

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Velvet-Project/velvet-server/internal/postgresconn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// writeCounter counts rows the server writes, per table and operation, and
// the transactions that wrote at least one row. It is attached from outside
// the server, as a pgx query tracer, so storage code is measured exactly as
// it runs in production. PostgreSQL reports a statement's affected rows
// under its command tag (an upsert counts as an insert; cascaded deletes are
// not seen).
type writeCounter struct {
	mutex      sync.Mutex
	rows       map[string]int64 // "table op" -> rows
	txns       int64
	statements int64 // write statements, including ones that changed no rows
}

func newWriteCounter() *writeCounter { return &writeCounter{rows: map[string]int64{}} }

func (counter *writeCounter) addRows(table, op string, rows int64) {
	counter.mutex.Lock()
	counter.rows[table+" "+op] += rows
	counter.mutex.Unlock()
}

func (counter *writeCounter) addTxn() {
	counter.mutex.Lock()
	counter.txns++
	counter.mutex.Unlock()
}

func (counter *writeCounter) addStatement() {
	counter.mutex.Lock()
	counter.statements++
	counter.mutex.Unlock()
}

// writeSnapshot is a point-in-time copy; subtracting two gives a window.
type writeSnapshot struct {
	Rows       map[string]int64 `json:"rows"`
	Txns       int64            `json:"transactions"`
	Statements int64            `json:"statements,omitempty"`
}

func (counter *writeCounter) snapshot() writeSnapshot {
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	rows := make(map[string]int64, len(counter.rows))
	for key, value := range counter.rows {
		rows[key] = value
	}
	return writeSnapshot{Rows: rows, Txns: counter.txns, Statements: counter.statements}
}

func (later writeSnapshot) minus(earlier writeSnapshot) writeSnapshot {
	rows := map[string]int64{}
	for key, value := range later.Rows {
		if delta := value - earlier.Rows[key]; delta != 0 {
			rows[key] = delta
		}
	}
	return writeSnapshot{Rows: rows, Txns: later.Txns - earlier.Txns, Statements: later.Statements - earlier.Statements}
}

func (snapshot writeSnapshot) totalRows() int64 {
	var total int64
	for _, value := range snapshot.Rows {
		total += value
	}
	return total
}

// topTables lists the busiest "table op" keys, largest first.
func (snapshot writeSnapshot) topTables(limit int) []tableWrites {
	result := make([]tableWrites, 0, len(snapshot.Rows))
	for key, value := range snapshot.Rows {
		result = append(result, tableWrites{Key: key, Rows: value})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Rows != result[j].Rows {
			return result[i].Rows > result[j].Rows
		}
		return result[i].Key < result[j].Key
	})
	if len(result) > limit {
		result = result[:limit]
	}
	return result
}

type tableWrites struct {
	Key  string `json:"table"`
	Rows int64  `json:"rows"`
}

// PostgreSQL: the server's DSN becomes the name of a registered pgx
// configuration whose tracer counts writes. Storage retains that tracer
// alongside its request diagnostics.
func countingPostgresDSN(dsn string, counter *writeCounter) (string, func(), error) {
	config, err := postgresconn.ParseConfig(dsn)
	if err != nil {
		// pgx's parse error quotes the DSN.
		return "", nil, errors.New("parse the PostgreSQL DSN to trace")
	}
	config.Tracer = &postgresWriteTracer{counter: counter}
	name := stdlib.RegisterConnConfig(config)
	return name, func() { stdlib.UnregisterConnConfig(name) }, nil
}

type postgresWriteTracer struct {
	counter *writeCounter
	dirty   sync.Map // *pgx.Conn -> struct{}: wrote rows in the open transaction
}

type traceSQLKey struct{}

func (tracer *postgresWriteTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, traceSQLKey{}, data.SQL)
}

func (tracer *postgresWriteTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	tag := data.CommandTag
	if data.Err == nil {
		op := ""
		switch {
		case tag.Insert():
			op = "insert"
		case tag.Update():
			op = "update"
		case tag.Delete():
			op = "delete"
		case strings.HasPrefix(tag.String(), "MERGE"):
			op = "merge"
		}
		if op != "" {
			tracer.counter.addStatement()
			if rows := tag.RowsAffected(); rows > 0 {
				statement, _ := ctx.Value(traceSQLKey{}).(string)
				tracer.counter.addRows(writeTable(statement), op, rows)
				tracer.dirty.Store(conn, struct{}{})
			}
		}
	}
	// Idle after the statement: an autocommit write or a COMMIT/ROLLBACK
	// just ended the transaction.
	if conn.PgConn().TxStatus() == 'I' {
		if _, wrote := tracer.dirty.LoadAndDelete(conn); wrote && tag.String() != "ROLLBACK" {
			tracer.counter.addTxn()
		}
	}
}

var writeTablePattern = regexp.MustCompile(`(?is)\b(?:INSERT\s+INTO|UPDATE|DELETE\s+FROM|MERGE\s+INTO)\s+(?:ONLY\s+)?"?([A-Za-z_][A-Za-z0-9_.]*)"?`)

// writeTable names the first table a write statement targets. It is an
// attribution aid only; row totals never depend on it.
func writeTable(statement string) string {
	match := writeTablePattern.FindStringSubmatch(statement)
	if match == nil {
		return "unknown"
	}
	name := strings.ToLower(match[1])
	if index := strings.LastIndexByte(name, '.'); index >= 0 {
		name = name[index+1:]
	}
	return name
}
