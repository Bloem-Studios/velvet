package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

type CatalogEvent struct {
	ID, Type, Origin, TransactionID, OrderingKey string
	Sequence                                     int64
	Trace                                        []string
	Payload                                      json.RawMessage
	OccurredAt                                   time.Time
}

const maxPendingCatalogEvents = 10000
const maxCatalogImageEventItems = 100

func (database *Database) enqueueCatalogImageChangedTx(ctx context.Context, tx *sql.Tx, libraryID, operation string,
	imageIDs []string) error {
	if libraryID == "" || operation == "" || len(imageIDs) == 0 {
		return errors.New("catalog image event is invalid")
	}
	for offset := 0; offset < len(imageIDs); offset += maxCatalogImageEventItems {
		end := min(offset+maxCatalogImageEventItems, len(imageIDs))
		payload, err := json.Marshal(map[string]any{"operation": operation, "libraryId": libraryID,
			"imageIds": imageIDs[offset:end]})
		if err != nil {
			return fmt.Errorf("encode catalog image event: %w", err)
		}
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.images", payload); err != nil {
			return err
		}
	}
	return nil
}

func (database *Database) enqueueCatalogChangedTx(ctx context.Context, tx *sql.Tx, orderingKey string,
	payload json.RawMessage) error {
	if orderingKey == "" || !json.Valid(payload) || len(payload) > 1<<20 {
		return errors.New("catalog event is invalid")
	}
	trace := extensions.EventTrace(ctx)
	if _, err := extensions.WithEventTrace(ctx, trace); err != nil {
		return err
	}
	traceJSON, err := json.Marshal(trace)
	if err != nil {
		return fmt.Errorf("encode catalog event ancestry: %w", err)
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM catalog_event_outbox`).Scan(&pending); err != nil {
		return fmt.Errorf("count pending catalog events: %w", err)
	}
	if pending >= maxPendingCatalogEvents {
		return errors.New("catalog event outbox reached its safe bound")
	}
	result, err := tx.ExecContext(ctx, `UPDATE catalog_event_sequence SET value = value + 1 WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("advance catalog event sequence: %w", err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return fmt.Errorf("advance catalog event sequence: singleton missing")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, `SELECT value FROM catalog_event_sequence WHERE id = 1`).Scan(&sequence); err != nil {
		return fmt.Errorf("read catalog event sequence: %w", err)
	}
	id, err := newUUID()
	if err != nil {
		return fmt.Errorf("create catalog event identifier: %w", err)
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_event_outbox
		(id, event_type, origin, transaction_id, ordering_key, sequence, payload_json, occurred_at,
		 attempts, last_error, trace_json) VALUES (?, 'catalog.changed', 'core', ?, ?, ?, ?, ?, 0, '', ?)`),
		id, id, orderingKey, sequence, string(payload), now.Format(time.RFC3339Nano), string(traceJSON))
	if err != nil {
		return fmt.Errorf("enqueue catalog event: %w", err)
	}
	return nil
}

// CatalogChangeGeneration returns the committed catalog change generation. Every catalog mutation
// (entity create, update, delete, merge, unmerge, relationship changes, assisted apply, scan and
// metadata ingestion, imports) advances it in the same transaction that enqueues its catalog event,
// so read models may key derived caches on it instead of relying on callers to invalidate them.
func (database *Database) CatalogChangeGeneration(ctx context.Context) (int64, error) {
	var generation int64
	if err := database.sql.QueryRowContext(ctx, `SELECT value FROM catalog_event_sequence WHERE id = 1`).
		Scan(&generation); err != nil {
		return 0, fmt.Errorf("read catalog change generation: %w", err)
	}
	return generation, nil
}

func (database *Database) ListPendingCatalogEvents(ctx context.Context, limit int) ([]CatalogEvent, error) {
	if limit < 1 || limit > 500 {
		return nil, errors.New("catalog event limit is invalid")
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id, event_type, origin, transaction_id,
		ordering_key, sequence, payload_json, occurred_at, trace_json FROM catalog_event_outbox
		ORDER BY sequence, id LIMIT ?`), limit)
	if err != nil {
		return nil, fmt.Errorf("list catalog event outbox: %w", err)
	}
	defer rows.Close()
	events := make([]CatalogEvent, 0, limit)
	for rows.Next() {
		var event CatalogEvent
		var payload, occurredAt string
		var trace sql.NullString
		if err := rows.Scan(&event.ID, &event.Type, &event.Origin, &event.TransactionID, &event.OrderingKey,
			&event.Sequence, &payload, &occurredAt, &trace); err != nil {
			return nil, fmt.Errorf("scan catalog event: %w", err)
		}
		// NULL is the additive migration value for previously committed rows.
		if trace.Valid && trace.String != "" {
			if len(trace.String) > extensions.MaximumEventTrace*(160*6+3)+2 || json.Unmarshal([]byte(trace.String), &event.Trace) != nil {
				return nil, errors.New("catalog event outbox contains invalid ancestry")
			}
		}
		if _, err := extensions.WithEventTrace(ctx, event.Trace); err != nil {
			return nil, err
		}
		event.Payload = json.RawMessage(payload)
		event.OccurredAt, err = time.Parse(time.RFC3339Nano, occurredAt)
		if err != nil || !json.Valid(event.Payload) {
			return nil, errors.New("catalog event outbox contains invalid data")
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate catalog event outbox: %w", err)
	}
	return events, nil
}

func (database *Database) MarkCatalogEventDispatched(ctx context.Context, id string) error {
	result, err := database.sql.ExecContext(ctx,
		database.bind(`DELETE FROM catalog_event_outbox WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("mark catalog event dispatched: %w", err)
	}
	if affected, err := result.RowsAffected(); err != nil || affected > 1 {
		return fmt.Errorf("mark catalog event dispatched: invalid affected count")
	}
	return nil
}

func (database *Database) RecordCatalogEventFailure(ctx context.Context, id, message string) error {
	if len(message) > 500 {
		message = message[:500]
	}
	_, err := database.sql.ExecContext(ctx, database.bind(`UPDATE catalog_event_outbox
		SET attempts = attempts + 1, last_error = ? WHERE id = ?`), message, id)
	if err != nil {
		return fmt.Errorf("record catalog event failure: %w", err)
	}
	return nil
}

// MarkDirectoryDerivedFieldsChanged is the one call a writer of stored per-entity derived values
// (a performer's gender, category membership, per-format scene counts) makes after recomputing
// them. Directory snapshots and cached first pages are keyed by the catalog
// generation and the query, so it advances the generation with a catalog.entities event
// (operation "derived_fields_changed"): every directory read after it rebuilds its order from the
// new values. A walk already in progress keeps the snapshot it started on, by design, until it
// ends or its snapshot expires; its rows are read fresh on every page. A writer already inside a
// transaction calls MarkDirectoryDerivedFieldsChangedTx in it instead.
func (database *Database) MarkDirectoryDerivedFieldsChanged(ctx context.Context, reason string) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin derived fields change: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.MarkDirectoryDerivedFieldsChangedTx(ctx, tx, reason); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit derived fields change: %w", err)
	}
	return nil
}

// MarkDirectoryDerivedFieldsChangedTx is MarkDirectoryDerivedFieldsChanged inside tx: the
// directory sees the new values exactly when tx commits them.
func (database *Database) MarkDirectoryDerivedFieldsChangedTx(ctx context.Context, tx *sql.Tx, reason string) error {
	payload, err := json.Marshal(map[string]string{"operation": "derived_fields_changed", "reason": reason})
	if err != nil {
		return fmt.Errorf("encode derived fields change: %w", err)
	}
	return database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities", payload)
}
