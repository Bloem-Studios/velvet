package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// holdTimeLayout is fixed-width UTC, so stored holds compare in time order
// as text. parseTime reads it as RFC 3339.
const holdTimeLayout = "2006-01-02T15:04:05.000000000Z"

func formatHoldTime(value time.Time) string { return value.UTC().Format(holdTimeLayout) }

// MetadataProviderHold returns the end of the provider's Provider Hold, or
// the zero time when the provider has never been held. A past end means the
// hold is over.
func (database *Database) MetadataProviderHold(ctx context.Context, providerID string) (time.Time, error) {
	return database.metadataProviderHold(ctx, database.sql, providerID)
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (database *Database) metadataProviderHold(ctx context.Context, querier rowQuerier, providerID string) (time.Time, error) {
	var stored sql.NullString
	err := querier.QueryRowContext(ctx, database.bind(`SELECT hold_until FROM metadata_providers WHERE id=?`),
		providerID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrMetadataProviderNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read metadata provider hold: %w", err)
	}
	if !stored.Valid || stored.String == "" {
		return time.Time{}, nil
	}
	return parseTime(stored.String)
}

// ExtendMetadataProviderHold holds the provider until at least until and
// returns the hold in force. The provider row is locked for the update, so
// it only ever extends: of concurrent holds, the longest one stays. Targets
// an earlier hold deferred move with it, so every target a hold deferred
// sits at the hold's current end, where clearing finds it.
func (database *Database) ExtendMetadataProviderHold(ctx context.Context, providerID string,
	until time.Time) (time.Time, error) {
	return database.ExtendMetadataProviderHoldBecause(ctx, providerID, until, "")
}

// Provider Hold reasons: the provider named how long to wait (Retry-After on
// a 429 or 503), or it throttled without naming a time and is held a minute.
const (
	MetadataProviderHoldRetryAfter  = "retry_after"
	MetadataProviderHoldRateLimited = "rate_limited"
)

// ExtendMetadataProviderHoldBecause is ExtendMetadataProviderHold that also
// records why the provider is held and when, whenever the hold is extended;
// an empty reason records none. A hold that is not extended keeps its reason.
func (database *Database) ExtendMetadataProviderHoldBecause(ctx context.Context, providerID string,
	until time.Time, reason string) (time.Time, error) {
	if providerID == "" || len(reason) > 80 {
		return time.Time{}, ErrMetadataProviderInvalid
	}
	if until.IsZero() {
		return database.MetadataProviderHold(ctx, providerID)
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("begin metadata provider hold: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	current, err := database.lockMetadataProviderHold(ctx, tx, providerID)
	if err != nil {
		return time.Time{}, err
	}
	if !until.After(current) {
		return current, nil
	}
	var storedReason sql.NullString
	if reason != "" {
		storedReason = sql.NullString{String: reason, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_providers SET hold_until=?,hold_reason=?,hold_set_at=?
		WHERE id=?`), formatHoldTime(until), storedReason, formatTime(time.Now()), providerID); err != nil {
		return time.Time{}, fmt.Errorf("extend metadata provider hold: %w", err)
	}
	if !current.IsZero() {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_refresh_targets
			SET next_refresh_at=? WHERE provider_id=? AND next_refresh_at=?`),
			formatTime(until), providerID, formatTime(current)); err != nil {
			return time.Time{}, fmt.Errorf("move held metadata refreshes: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, fmt.Errorf("commit metadata provider hold: %w", err)
	}
	return until, nil
}

// ClearMetadataProviderHold ends the provider's Provider Hold now, for an
// administrator. In the same transaction the targets the hold deferred,
// which sit at its end, become due now; targets due later for their own
// reasons keep their time. The event records the actor, the hold that
// ended, and how many targets moved. Clearing an unheld provider changes
// nothing.
func (database *Database) ClearMetadataProviderHold(ctx context.Context, providerID,
	actor string) (MetadataProvider, error) {
	actor = strings.TrimSpace(actor)
	if providerID == "" || actor == "" || len(actor) > 191 {
		return MetadataProvider{}, ErrMetadataProviderInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return MetadataProvider{}, fmt.Errorf("begin metadata provider hold clear: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	previous, err := database.lockMetadataProviderHold(ctx, tx, providerID)
	if err != nil {
		return MetadataProvider{}, err
	}
	if !previous.IsZero() {
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_providers
			SET hold_until=NULL,hold_reason=NULL,hold_set_at=NULL WHERE id=?`), providerID); err != nil {
			return MetadataProvider{}, fmt.Errorf("clear metadata provider hold: %w", err)
		}
		rescheduled := int64(0)
		if previous.After(now) {
			result, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_refresh_targets
				SET next_refresh_at=?,updated_at=? WHERE provider_id=? AND next_refresh_at=?`),
				formatTime(now), formatTime(now), providerID, formatTime(previous))
			if err != nil {
				return MetadataProvider{}, fmt.Errorf("reschedule held metadata refreshes: %w", err)
			}
			if rescheduled, err = result.RowsAffected(); err != nil {
				return MetadataProvider{}, fmt.Errorf("inspect held metadata refreshes: %w", err)
			}
		}
		var libraryID string
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM metadata_providers WHERE id=?`),
			providerID).Scan(&libraryID); err != nil {
			return MetadataProvider{}, fmt.Errorf("read metadata provider library: %w", err)
		}
		detail, _ := json.Marshal(map[string]any{"previousHoldUntil": previous.UTC().Format(time.RFC3339Nano),
			"rescheduledTargets": rescheduled})
		if err := database.insertMetadataProviderEvent(ctx, tx, MetadataProviderEvent{ProviderID: providerID,
			LibraryID: libraryID, Action: MetadataProviderHoldCleared, Actor: actor, DetailJSON: detail,
			OccurredAt: now}); err != nil {
			return MetadataProvider{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return MetadataProvider{}, fmt.Errorf("commit metadata provider hold clear: %w", err)
	}
	return database.GetMetadataProvider(ctx, providerID)
}

// MetadataProviderHoldReason returns why the provider's hold was last set
// and when, or "" and the zero time when no reason was recorded.
func (database *Database) MetadataProviderHoldReason(ctx context.Context, providerID string) (string, time.Time, error) {
	var reason, setAt sql.NullString
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT hold_reason,hold_set_at FROM metadata_providers
		WHERE id=?`), providerID).Scan(&reason, &setAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrMetadataProviderNotFound
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read metadata provider hold reason: %w", err)
	}
	if !reason.Valid || reason.String == "" {
		return "", time.Time{}, nil
	}
	var at time.Time
	if setAt.Valid && setAt.String != "" {
		if at, err = parseTime(setAt.String); err != nil {
			return "", time.Time{}, err
		}
	}
	return reason.String, at, nil
}

// lockMetadataProviderHold reads the provider's hold inside tx, locking the
// provider row so extending, clearing and deferring to the hold take turns.
func (database *Database) lockMetadataProviderHold(ctx context.Context, tx *sql.Tx,
	providerID string) (time.Time, error) {
	var stored sql.NullString
	err := tx.QueryRowContext(ctx, database.bind(`SELECT hold_until FROM metadata_providers WHERE id=?`+
		database.metadataMatchWriteLock()), providerID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrMetadataProviderNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read metadata provider hold: %w", err)
	}
	if !stored.Valid || stored.String == "" {
		return time.Time{}, nil
	}
	return parseTime(stored.String)
}

// DeferHeldMetadataProviderRefresh moves a due refresh target to the end of
// its provider's hold when the provider is held at now, so the scheduler
// skips it without losing it. It reports whether the provider was held. A
// target another pass already moved or advanced is ErrJobConflict.
func (database *Database) DeferHeldMetadataProviderRefresh(ctx context.Context,
	target MetadataProviderRefreshTarget, now time.Time) (time.Time, bool, error) {
	if target.ProviderID == "" || target.EntityID == "" || target.DueAt.IsZero() || now.IsZero() {
		return time.Time{}, false, ErrMetadataProviderInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("begin held metadata refresh: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	until, err := database.lockMetadataProviderHold(ctx, tx, target.ProviderID)
	if err != nil {
		return time.Time{}, false, err
	}
	if !until.After(now) {
		return time.Time{}, false, nil
	}
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_refresh_targets
		SET next_refresh_at=?,updated_at=? WHERE provider_id=? AND entity_id=? AND next_refresh_at=?`),
		formatTime(until), formatTime(now), target.ProviderID, target.EntityID, formatTime(target.DueAt))
	if err != nil {
		return time.Time{}, false, fmt.Errorf("defer held metadata refresh: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return time.Time{}, false, fmt.Errorf("inspect held metadata refresh: %w", err)
	}
	if changed != 1 {
		return time.Time{}, false, ErrJobConflict
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, false, fmt.Errorf("commit held metadata refresh: %w", err)
	}
	return until, true, nil
}
