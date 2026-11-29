package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

var ErrInvalidAuditEvent = errors.New("invalid authorization audit event")

type AuthorizationAuditEvent struct {
	ID                 string
	ActorKind          string
	ActorSubjectDigest string
	ActorRole          string
	Action             string
	Outcome            string
	RequestID          string
	// Target names what the action applied to with opaque ids and counts
	// only; empty when the action has no target.
	Target    string
	CreatedAt time.Time
}

type RecordAuthorizationAuditEventParams struct {
	ActorKind          string
	ActorSubjectDigest string
	ActorRole          string
	Action             string
	Outcome            string
	RequestID          string
	Target             string
}

func (database *Database) RecordAuthorizationAuditEvent(ctx context.Context,
	params RecordAuthorizationAuditEventParams) (AuthorizationAuditEvent, error) {
	return database.recordAuthorizationAuditEvent(ctx, database.sql, params)
}

// recordAuthorizationAuditEvent inserts through executor, so a change and its
// audit can commit in one transaction.
func (database *Database) recordAuthorizationAuditEvent(ctx context.Context, executor scanJobExecer,
	params RecordAuthorizationAuditEventParams) (AuthorizationAuditEvent, error) {
	if !validAuditValue(params.ActorKind, 24) || len(params.ActorSubjectDigest) != 64 ||
		!validAuditValue(params.ActorRole, 24) || !validAuditValue(params.Action, 160) ||
		!validAuditValue(params.Outcome, 24) || !validAuditValue(params.RequestID, 64) ||
		params.Target != "" && !validAuditValue(params.Target, 255) {
		return AuthorizationAuditEvent{}, ErrInvalidAuditEvent
	}
	id, err := newUUID()
	if err != nil {
		return AuthorizationAuditEvent{}, fmt.Errorf("create authorization audit identifier: %w", err)
	}
	event := AuthorizationAuditEvent{ID: id, ActorKind: strings.TrimSpace(params.ActorKind),
		ActorSubjectDigest: strings.ToLower(strings.TrimSpace(params.ActorSubjectDigest)),
		ActorRole:          strings.TrimSpace(params.ActorRole), Action: strings.TrimSpace(params.Action),
		Outcome: strings.TrimSpace(params.Outcome), RequestID: strings.TrimSpace(params.RequestID),
		Target: strings.TrimSpace(params.Target), CreatedAt: database.nextAuditTime()}
	if _, err := executor.ExecContext(ctx, database.bind(`INSERT INTO authorization_audit_events
		(id, actor_kind, actor_subject_digest, actor_role, action, outcome, request_id, target, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`), event.ID, event.ActorKind, event.ActorSubjectDigest,
		event.ActorRole, event.Action, event.Outcome, event.RequestID, event.Target, formatTime(event.CreatedAt)); err != nil {
		return AuthorizationAuditEvent{}, fmt.Errorf("record authorization audit event: %w", err)
	}
	return event, nil
}

// auditCreatedOrderSQL is the creation time of an audit event as a key whose
// text order is time order (observedOrderSQL). The stored created_at text
// drops trailing zeros of the fraction, so its own order is not time order
// ("…:05.123Z" sorts after "…:05.1234Z"). The order index
// (authorizationAuditOrderIndexSQL), the list's ORDER BY and the prune's
// WHERE all use this one expression: PostgreSQL uses an expression index
// only for the expression it was built on. Every row is keyed by the
// index itself, whichever server version inserted it.
var auditCreatedOrderSQL = observedOrderSQL("created_at")

// authorizationAuditOrderIndexSQL creates the index the audit list and the
// retention prune read: the creation-time key, then id.
var authorizationAuditOrderIndexSQL = `CREATE INDEX IF NOT EXISTS authorization_audit_events_order_idx
	ON authorization_audit_events (` + auditCreatedOrderSQL + `, id)`

// authorizationAuditListSQL lists a page of audit events, newest first.
var authorizationAuditListSQL = `SELECT id, actor_kind, actor_subject_digest, actor_role, action, outcome,
	request_id, target, created_at FROM authorization_audit_events
	ORDER BY ` + auditCreatedOrderSQL + ` DESC, id DESC LIMIT ?`

// authorizationAuditPruneSQL deletes the audit events created before a key
// (observedOrderKey).
var authorizationAuditPruneSQL = `DELETE FROM authorization_audit_events WHERE ` + auditCreatedOrderSQL + ` < ?`

// auditClockMaxLead bounds how far ahead of the wall clock nextAuditTime may
// hold audit times after the clock stepped back. A longer step is taken as
// it is: holding events ahead for hours would misstate when they happened
// and keep them from retention pruning as long.
const auditClockMaxLead = 5 * time.Minute

// nextAuditTime is the time a new audit event is recorded at: the wall clock,
// but later than the previous event this Database recorded, so its events
// keep their order (a request's "attempted" and "succeeded" events are
// recorded in turn) when the clock repeats a reading or steps back by up to
// auditClockMaxLead. Times compare as the wall times that are stored:
// Round(0) drops a monotonic reading, which does not step back with the wall
// clock. After a longer step the event takes the wall clock and sorts before
// the events recorded just ahead of it, and a warning says so.
func (database *Database) nextAuditTime() time.Time {
	database.auditTimeMu.Lock()
	defer database.auditTimeMu.Unlock()
	now := time.Now
	if database.auditClock != nil {
		now = database.auditClock
	}
	at := now().Round(0).UTC()
	if last := database.lastAuditTime; !last.IsZero() && !at.After(last) {
		if held := last.Add(time.Nanosecond); held.Sub(at) <= auditClockMaxLead {
			at = held
		} else {
			slog.Warn("the wall clock stepped back; audit events recorded from now sort before earlier ones",
				"last_recorded", formatTime(last), "now", formatTime(at))
		}
	}
	database.lastAuditTime = at
	return at
}

// ListAuthorizationAuditEvents lists the newest events first, by creation time
// (auditCreatedOrderSQL) read through the order index. Events created at the
// same instant, which only different servers can record, order by id.
func (database *Database) ListAuthorizationAuditEvents(ctx context.Context,
	limit int) ([]AuthorizationAuditEvent, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInvalidAuditEvent
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(authorizationAuditListSQL), limit)
	if err != nil {
		return nil, fmt.Errorf("list authorization audit events: %w", err)
	}
	defer rows.Close()
	events := make([]AuthorizationAuditEvent, 0)
	for rows.Next() {
		var event AuthorizationAuditEvent
		var createdAt string
		if err := rows.Scan(&event.ID, &event.ActorKind, &event.ActorSubjectDigest, &event.ActorRole,
			&event.Action, &event.Outcome, &event.RequestID, &event.Target, &createdAt); err != nil {
			return nil, fmt.Errorf("scan authorization audit event: %w", err)
		}
		parsed, err := parseTime(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse authorization audit event time: %w", err)
		}
		event.CreatedAt = parsed
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate authorization audit events: %w", err)
	}
	return events, nil
}

// PruneAuthorizationAuditEvents deletes the events created before the given
// time, compared as time (auditCreatedOrderSQL) through the order index, not
// as text.
func (database *Database) PruneAuthorizationAuditEvents(ctx context.Context, before time.Time) (int64, error) {
	if before.IsZero() {
		return 0, ErrInvalidAuditEvent
	}
	result, err := database.sql.ExecContext(ctx, database.bind(authorizationAuditPruneSQL), observedOrderKey(before))
	if err != nil {
		return 0, fmt.Errorf("prune authorization audit events: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned authorization audit events: %w", err)
	}
	return deleted, nil
}

func validAuditValue(value string, maximum int) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= maximum && !strings.ContainsAny(value, "\x00\r\n")
}
