package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type UserDataHandoffResume struct {
	Subject    string    `json:"subject"`
	LibraryID  string    `json:"libraryId"`
	SceneID    string    `json:"sceneId"`
	PositionMS int64     `json:"positionMs"`
	DurationMS int64     `json:"durationMs"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type UserDataHandoffFavorite struct {
	Subject   string    `json:"subject"`
	LibraryID string    `json:"libraryId"`
	SceneID   string    `json:"sceneId"`
	CreatedAt time.Time `json:"createdAt"`
}

// UserDataHandoff carries legacy rows to the provider before Core drops its tables.
type UserDataHandoff struct {
	Resume    []UserDataHandoffResume   `json:"resume"`
	Favorites []UserDataHandoffFavorite `json:"favorites"`
}

func (handoff UserDataHandoff) Empty() bool {
	return len(handoff.Resume) == 0 && len(handoff.Favorites) == 0
}

// mergeUserDataHandoff keeps the newest resume and earliest favorite on conflict.
func mergeUserDataHandoff(primary, secondary UserDataHandoff) UserDataHandoff {
	merged := UserDataHandoff{}
	seen := map[[3]string]int{}
	for _, rows := range [][]UserDataHandoffResume{primary.Resume, secondary.Resume} {
		for _, row := range rows {
			key := [3]string{row.Subject, row.LibraryID, row.SceneID}
			if index, exists := seen[key]; !exists {
				seen[key] = len(merged.Resume)
				merged.Resume = append(merged.Resume, row)
			} else if row.UpdatedAt.After(merged.Resume[index].UpdatedAt) {
				merged.Resume[index] = row
			}
		}
	}
	seen = map[[3]string]int{}
	for _, rows := range [][]UserDataHandoffFavorite{primary.Favorites, secondary.Favorites} {
		for _, row := range rows {
			key := [3]string{row.Subject, row.LibraryID, row.SceneID}
			if index, exists := seen[key]; !exists {
				seen[key] = len(merged.Favorites)
				merged.Favorites = append(merged.Favorites, row)
			} else if row.CreatedAt.Before(merged.Favorites[index].CreatedAt) {
				merged.Favorites[index] = row
			}
		}
	}
	sort.Slice(merged.Resume, func(i, j int) bool { return merged.Resume[i].Subject < merged.Resume[j].Subject })
	sort.Slice(merged.Favorites, func(i, j int) bool { return merged.Favorites[i].Subject < merged.Favorites[j].Subject })
	return merged
}

// userDataHandoffLockKey serializes the runtime handoff across replicas
// ("velvetud") so only one of them can read rows to export.
const userDataHandoffLockKey int64 = 0x76656c7665747564

type handoffSQL interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ReconcileUserDataHandoff exports legacy rows and, only after that export
// acknowledges them, drops the subject-scoped tables in the same transaction.
// Empty tables are removed without calling the exporter. A missing exporter or
// a failed export leaves every legacy table in place.
func (database *Database) ReconcileUserDataHandoff(ctx context.Context) error {
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin user-data handoff: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	if _, err := transaction.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", userDataHandoffLockKey); err != nil {
		return fmt.Errorf("lock user-data handoff: %w", err)
	}
	if err := database.handOffHomeRails(ctx, transaction); err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit user-data handoff: %w", err)
	}
	return nil
}

// LegacyUserDataPending reports whether subject-scoped home-rail rows still
// live in Core. An empty, absent, or unrecognized table is not pending.
// Availability calls this on requests, so inspect only the schema and at most
// one row per recognized table. Full row validation belongs to reconciliation.
func (database *Database) LegacyUserDataPending(ctx context.Context) (bool, error) {
	for _, source := range []struct {
		table   string
		columns []string
	}{
		{"home_rail_resume", []string{"subject", "library_id", "scene_id", "position_ms", "duration_ms", "updated_at"}},
		{"home_rail_favorites", []string{"subject", "library_id", "scene_id", "created_at"}},
		{"scene_resume", []string{"subject", "library_id", "scene_id", "position_ms", "duration_ms", "updated_at"}},
		{"scene_favorites", []string{"subject", "library_id", "scene_id", "created_at"}},
	} {
		columns, err := database.tableColumns(ctx, database.sql, source.table)
		if err != nil {
			return false, err
		}
		if !hasColumns(columns, source.columns...) {
			continue
		}
		var marker int
		err = database.sql.QueryRowContext(ctx, `SELECT 1 FROM `+source.table+` LIMIT 1`).Scan(&marker)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("inspect %s legacy user data: %w", source.table, err)
		}
		return true, nil
	}
	return false, nil
}

// handOffHomeRails exports subject-scoped rows to the plugin before dropping
// their tables in one transaction. A failed export rolls back every database
// change; retries replay idempotent imports after partial success.
func (database *Database) handOffHomeRails(ctx context.Context, transaction handoffSQL) error {
	handoff, drop, err := database.collectLegacyUserData(ctx, transaction)
	if err != nil {
		return err
	}
	if !handoff.Empty() {
		if database.userDataExporter == nil {
			return errors.New("user-data plugin export is not configured")
		}
		if err := database.userDataExporter(ctx, handoff); err != nil {
			return fmt.Errorf("import Core rows into user-data plugin: %w", err)
		}
	}
	for _, table := range drop {
		if _, err := transaction.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("drop %s: %w", table, err)
		}
	}
	return nil
}

func (database *Database) collectLegacyUserData(ctx context.Context, transaction handoffSQL) (UserDataHandoff, []string, error) {
	handoff := UserDataHandoff{}
	sources := []struct {
		resume, favorites string
	}{
		{"home_rail_resume", "home_rail_favorites"},
		{"scene_resume", "scene_favorites"},
	}
	drop := []string{}
	for _, source := range sources {
		resumeColumns, err := database.tableColumns(ctx, transaction, source.resume)
		if err != nil {
			return UserDataHandoff{}, nil, err
		}
		if hasColumns(resumeColumns, "subject", "library_id", "scene_id", "position_ms", "duration_ms", "updated_at") {
			rows, err := readHandoffResume(ctx, transaction, source.resume)
			if err != nil {
				return UserDataHandoff{}, nil, err
			}
			handoff = mergeUserDataHandoff(handoff, UserDataHandoff{Resume: rows})
			drop = append(drop, source.resume)
		}
		favoriteColumns, err := database.tableColumns(ctx, transaction, source.favorites)
		if err != nil {
			return UserDataHandoff{}, nil, err
		}
		if hasColumns(favoriteColumns, "subject", "library_id", "scene_id", "created_at") {
			rows, err := readHandoffFavorites(ctx, transaction, source.favorites)
			if err != nil {
				return UserDataHandoff{}, nil, err
			}
			handoff = mergeUserDataHandoff(handoff, UserDataHandoff{Favorites: rows})
			drop = append(drop, source.favorites)
		}
	}
	return handoff, drop, nil
}

func hasColumns(present map[string]bool, columns ...string) bool {
	if len(present) == 0 {
		return false
	}
	for _, column := range columns {
		if !present[column] {
			return false
		}
	}
	return true
}

func handoffTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999Z07"} {
		if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil && !parsed.IsZero() {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid legacy user-data timestamp")
}

func readHandoffResume(ctx context.Context, transaction handoffSQL, table string) ([]UserDataHandoffResume, error) {
	rows, err := transaction.QueryContext(ctx, `SELECT subject, library_id, scene_id, position_ms, duration_ms,
		CAST(updated_at AS TEXT) FROM `+table+` ORDER BY subject, library_id, scene_id`)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	result := []UserDataHandoffResume{}
	for rows.Next() {
		var row UserDataHandoffResume
		var updatedAt string
		if err := rows.Scan(&row.Subject, &row.LibraryID, &row.SceneID, &row.PositionMS, &row.DurationMS, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan %s: %w", table, err)
		}
		row.UpdatedAt, err = handoffTime(updatedAt)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", table, err)
	}
	return result, nil
}

func readHandoffFavorites(ctx context.Context, transaction handoffSQL, table string) ([]UserDataHandoffFavorite, error) {
	rows, err := transaction.QueryContext(ctx, `SELECT subject, library_id, scene_id, CAST(created_at AS TEXT)
		FROM `+table+` ORDER BY subject, library_id, scene_id`)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	result := []UserDataHandoffFavorite{}
	for rows.Next() {
		var row UserDataHandoffFavorite
		var createdAt string
		if err := rows.Scan(&row.Subject, &row.LibraryID, &row.SceneID, &createdAt); err != nil {
			return nil, fmt.Errorf("scan %s: %w", table, err)
		}
		row.CreatedAt, err = handoffTime(createdAt)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", table, err)
	}
	return result, nil
}

// importStandaloneHomeRails belongs to the immutable migration
// 20261005002000, which fresh databases still replay before the handoff
// migration removes its tables again. It copies rows written by the standalone
// server's subject-scoped scene_resume and scene_favorites tables; tables with
// any other shape are left untouched.
func (database *Database) importStandaloneHomeRails(ctx context.Context, transaction *sql.Tx) error {
	for _, item := range []struct {
		source, target string
		columns        []string
	}{
		{"scene_resume", "home_rail_resume",
			[]string{"subject", "library_id", "scene_id", "position_ms", "duration_ms", "updated_at"}},
		{"scene_favorites", "home_rail_favorites", []string{"subject", "library_id", "scene_id", "created_at"}},
	} {
		present, err := database.tableColumns(ctx, transaction, item.source)
		if err != nil {
			return err
		}
		if !hasColumns(present, item.columns...) {
			continue
		}
		columns := strings.Join(item.columns, ",")
		if _, err := transaction.ExecContext(ctx, `INSERT INTO `+item.target+` (`+columns+`)
			SELECT `+columns+` FROM `+item.source+` legacy WHERE EXISTS (SELECT 1 FROM scenes
				WHERE scenes.id = legacy.scene_id AND scenes.library_id = legacy.library_id)
			ON CONFLICT (subject, library_id, scene_id) DO NOTHING`); err != nil {
			return fmt.Errorf("import standalone %s: %w", item.source, err)
		}
	}
	return nil
}

func (database *Database) tableColumns(ctx context.Context, transaction handoffSQL, table string) (map[string]bool, error) {
	query := `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`
	rows, err := transaction.QueryContext(ctx, database.bind(query), table)
	if err != nil {
		return nil, fmt.Errorf("inspect %s columns: %w", table, err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("read %s column: %w", table, err)
		}
		columns[strings.ToLower(name)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s columns: %w", table, err)
	}
	return columns, nil
}
