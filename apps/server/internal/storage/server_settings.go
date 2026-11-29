package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ServerSetting reads one installation-wide setting.
func (database *Database) ServerSetting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`), key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// ClaimServerSetting records an installation-wide setting only when it is not
// yet set, and reports whether this call recorded it. Concurrent claims
// record exactly one value.
func (database *Database) ClaimServerSetting(ctx context.Context, key, value string) (bool, error) {
	result, err := database.sql.ExecContext(ctx, database.bind(
		`INSERT INTO server_settings (key,value,updated_at) VALUES (?,?,?) ON CONFLICT (key) DO NOTHING`),
		key, value, formatTime(time.Now()))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}
