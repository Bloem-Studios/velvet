// Package schema is Bloem's own migration track. Its tables are all named
// bloem_*, its history lives in bloem_schema_migrations, and it never touches
// upstream's schema_migrations or upstream tables, so upstream migrations and
// their prefix validation are unaffected. storage.Open runs Migrate after
// upstream's migrations on every start.
package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
)

// advisoryLockKey serializes fork migrations across replicas ("bloemmig").
// It differs from upstream's migration lock keys (0x76656c7665746d67 and +1).
const advisoryLockKey int64 = 0x626c6f656d6d6967

type step struct {
	version    int64
	name       string
	statements []string
}

// steps is the ordered fork migration list. Append only, with additive SQL
// (CREATE TABLE IF NOT EXISTS, CREATE INDEX IF NOT EXISTS) on bloem_ tables.
var steps = []step{
	{
		version: 1,
		name:    "activity",
		statements: []string{
			`CREATE TABLE IF NOT EXISTS bloem_account_profiles (
				account_digest TEXT PRIMARY KEY,
				display_name TEXT NOT NULL DEFAULT '',
				email TEXT NOT NULL DEFAULT '',
				preferred_username TEXT NOT NULL DEFAULT '',
				updated_at TIMESTAMPTZ NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS bloem_playback_session_context (
				session_id TEXT PRIMARY KEY,
				account_digest TEXT NOT NULL,
				library_id TEXT NOT NULL,
				scene_id TEXT NOT NULL,
				client_ip TEXT NOT NULL DEFAULT '',
				user_agent TEXT NOT NULL DEFAULT '',
				device_label TEXT NOT NULL DEFAULT '',
				intent TEXT NOT NULL DEFAULT '',
				executor TEXT NOT NULL DEFAULT '',
				executor_device TEXT NOT NULL DEFAULT '',
				width INT NOT NULL DEFAULT 0,
				height INT NOT NULL DEFAULT 0,
				bitrate BIGINT NOT NULL DEFAULT 0,
				created_at TIMESTAMPTZ NOT NULL
			)`,
			// Retention purges session context by age.
			`CREATE INDEX IF NOT EXISTS bloem_playback_session_context_created_idx
				ON bloem_playback_session_context (created_at)`,
			`CREATE TABLE IF NOT EXISTS bloem_play_log (
				id TEXT PRIMARY KEY,
				account_digest TEXT NOT NULL,
				library_id TEXT NOT NULL,
				scene_id TEXT NOT NULL,
				started_at TIMESTAMPTZ NOT NULL,
				last_activity_at TIMESTAMPTZ NOT NULL,
				ended_at TIMESTAMPTZ,
				watched_ms BIGINT NOT NULL DEFAULT 0,
				furthest_position_ms BIGINT NOT NULL DEFAULT 0,
				last_position_ms BIGINT NOT NULL DEFAULT 0,
				duration_ms BIGINT NOT NULL DEFAULT 0,
				completed BOOLEAN NOT NULL DEFAULT false,
				intent TEXT NOT NULL DEFAULT '',
				executor TEXT NOT NULL DEFAULT '',
				executor_device TEXT NOT NULL DEFAULT '',
				width INT NOT NULL DEFAULT 0,
				height INT NOT NULL DEFAULT 0,
				bitrate BIGINT NOT NULL DEFAULT 0,
				client_ip TEXT NOT NULL DEFAULT '',
				user_agent TEXT NOT NULL DEFAULT '',
				device_label TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX IF NOT EXISTS bloem_play_log_recent_idx
				ON bloem_play_log (last_activity_at DESC, id DESC)`,
			`CREATE INDEX IF NOT EXISTS bloem_play_log_account_scene_idx
				ON bloem_play_log (account_digest, scene_id, last_activity_at DESC)`,
			`CREATE INDEX IF NOT EXISTS bloem_play_log_library_idx
				ON bloem_play_log (library_id, last_activity_at DESC)`,
			`CREATE TABLE IF NOT EXISTS bloem_play_log_sessions (
				session_id TEXT PRIMARY KEY,
				play_id TEXT NOT NULL REFERENCES bloem_play_log(id) ON DELETE CASCADE,
				last_kind TEXT NOT NULL DEFAULT '',
				last_position_ms BIGINT NOT NULL DEFAULT 0,
				last_event_at TIMESTAMPTZ
			)`,
			// The cascade from a purged play row and the per-row session count
			// both look sessions up by play_id.
			`CREATE INDEX IF NOT EXISTS bloem_play_log_sessions_play_idx
				ON bloem_play_log_sessions (play_id)`,
		},
	},
}

// CurrentVersion is the newest fork schema version this server knows.
var CurrentVersion = steps[len(steps)-1].version

// Migrate brings the bloem_ tables up to CurrentVersion in one transaction,
// under a transaction-scoped advisory lock so concurrent starts apply each
// step once. A database whose fork schema is newer than this server's (an
// older image after a rollback) is left as it is, with a warning.
func Migrate(ctx context.Context, db *sql.DB) (err error) {
	if err := validateSteps(steps); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin bloem migration transaction: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", advisoryLockKey); err != nil {
		return fmt.Errorf("acquire bloem migration lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS bloem_schema_migrations (
		version BIGINT PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL
	)`); err != nil {
		return fmt.Errorf("create bloem migration history: %w", err)
	}

	var applied int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM bloem_schema_migrations").Scan(&applied); err != nil {
		return fmt.Errorf("read bloem migration history: %w", err)
	}
	if applied > CurrentVersion {
		// Safe only because fork steps stay additive: never drop, rename or narrow in a step.
		slog.Warn("bloem schema is newer than this server; applying nothing",
			"schema_version", applied, "server_version", CurrentVersion)
		_ = tx.Rollback() // nothing was written but the IF NOT EXISTS history table
		return nil
	}

	for _, s := range steps {
		if s.version <= applied {
			continue
		}
		for _, statement := range s.statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("apply bloem migration %d (%s): %w", s.version, s.name, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO bloem_schema_migrations (version, name, applied_at) VALUES ($1, $2, now())",
			s.version, s.name); err != nil {
			return fmt.Errorf("record bloem migration %d: %w", s.version, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit bloem migrations: %w", err)
	}
	return nil
}

func validateSteps(list []step) error {
	if len(list) == 0 {
		return errors.New("bloem migration list is empty")
	}
	var previous int64
	for _, s := range list {
		if s.version <= previous {
			return fmt.Errorf("bloem migration %d (%s) is out of order", s.version, s.name)
		}
		if s.name == "" || len(s.statements) == 0 {
			return fmt.Errorf("bloem migration %d is incomplete", s.version)
		}
		previous = s.version
	}
	return nil
}
