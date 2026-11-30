package activity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	// liveWindow is how recent a session's last started/progress report must
	// be for it to count as playing now. The player reports at most every
	// 15 s; the margin tolerates jitter and throttled background tabs.
	liveWindow = 90 * time.Second
	// liveMax caps the Now Playing list.
	liveMax = 200
	// historyDefaultLimit and historyMaxLimit bound one History page.
	historyDefaultLimit = 50
	historyMaxLimit     = 200
	// DefaultRetentionDays is how long play log rows are kept when the
	// configured retention is missing or not positive.
	DefaultRetentionDays = 365
	// contextRetention is how long per-session context rows are kept. A
	// session lives at most 24 h; its delivery is copied to the play row.
	contextRetention = 7 * 24 * time.Hour
)

// ErrInvalidCursor reports a History cursor this store did not issue.
var ErrInvalidCursor = errors.New("invalid bloem history cursor")

// retentionInterval is how often RunRetention purges after its first run.
// Tests shorten it.
var retentionInterval = 24 * time.Hour

// LiveSession is one upstream playback session that is playing now, with
// the viewer's name, the scene and library names, and the delivery.
type LiveSession struct {
	SessionID, AccountDigest, DisplayName, Email string
	LibraryID, LibraryName, SceneID, SceneTitle  string
	// Kind is the upstream activity_kind: started or progress.
	Kind, Intent, Executor, ExecutorDevice string
	ClientIP, DeviceLabel                  string
	PositionMS, DurationMS                 int64
	Width, Height                          int
	Bitrate                                int64
	// StartedAt is the session's creation; LastActivityAt its last report.
	StartedAt, LastActivityAt time.Time
}

// HistoryFilter narrows and pages ListHistory. Empty fields do not filter.
// From is inclusive and To exclusive, both on last activity. Query is a
// case-insensitive substring of the scene title. Limit defaults to 50 and
// is clamped to 200.
type HistoryFilter struct {
	AccountDigest, LibraryID, SceneID, Query, Intent string
	From, To                                         *time.Time
	Completed                                        *bool
	Cursor                                           string
	Limit                                            int
}

// HistoryEntry is one viewing (play log row) with its names joined.
type HistoryEntry struct {
	ID, AccountDigest, DisplayName, Email       string
	LibraryID, LibraryName, SceneID, SceneTitle string
	Intent, Executor, ExecutorDevice            string
	ClientIP, DeviceLabel                       string
	StartedAt, LastActivityAt                   time.Time
	EndedAt                                     *time.Time
	WatchedMS, FurthestPositionMS, DurationMS   int64
	Completed                                   bool
	Width, Height                               int
	Bitrate                                     int64
	// SessionCount is how many playback sessions fed this viewing.
	SessionCount int
}

// HistoryPage is one page of History, newest first. NextCursor is empty on
// the last page.
type HistoryPage struct {
	Items      []HistoryEntry
	NextCursor string
}

// Account is a person who has a profile or appears in the play log.
type Account struct {
	AccountDigest, DisplayName, Email string
	// LastPlayedAt is the newest last activity in the play log, nil when the
	// account has none.
	LastPlayedAt *time.Time
}

// ListLive returns the upstream playback sessions playing now, newest
// report first, at most 200: status not revoked or failed, not expired,
// last activity started or progress, reported within the last 90 s.
// Intent and rendition come from the Bloem session context when the session
// has one, else from the upstream session. Executor and executor device
// always come from the upstream session: upstream rewrites them after a
// GPU→software fallback, while the context keeps the plan-time values. IP
// and device label come only from the context.
// Upstream stores times as RFC 3339 text, so the filter casts them.
func (s *Store) ListLive(ctx context.Context) ([]LiveSession, error) {
	return s.listLive(ctx, s.db, "")
}

// querier is a *sql.DB or a *sql.Tx, so a read can run alone or in a
// snapshot with others (PersonDetail).
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// listLive is ListLive on q, only accountDigest's sessions when it is not
// empty.
func (s *Store) listLive(ctx context.Context, q querier, accountDigest string) ([]LiveSession, error) {
	now := s.now().UTC()
	args := []any{now.Add(-liveWindow), now, liveMax}
	owner := ""
	if accountDigest != "" {
		args = append(args, accountDigest)
		owner = `
			AND session.owner_subject_digest = $4`
	}
	rows, err := q.QueryContext(ctx, `SELECT session.id, session.owner_subject_digest,
		COALESCE(profile.display_name, ''), COALESCE(profile.email, ''),
		session.library_id, COALESCE(library.name, ''), session.scene_id, COALESCE(scene.title, ''),
		session.activity_kind,
		CASE WHEN context.session_id IS NULL THEN session.intent ELSE context.intent END,
		session.executor, session.executor_device,
		COALESCE(context.client_ip, ''), COALESCE(context.device_label, ''),
		session.activity_position_ms, session.activity_duration_ms,
		CASE WHEN context.session_id IS NULL THEN session.rendition_width ELSE context.width END,
		CASE WHEN context.session_id IS NULL THEN session.rendition_height ELSE context.height END,
		CASE WHEN context.session_id IS NULL THEN session.bitrate ELSE context.bitrate END,
		session.created_at, session.activity_occurred_at
		FROM playback_sessions session
		LEFT JOIN bloem_playback_session_context context ON context.session_id = session.id
		LEFT JOIN bloem_account_profiles profile ON profile.account_digest = session.owner_subject_digest
		LEFT JOIN scenes scene ON scene.id = session.scene_id
		LEFT JOIN libraries library ON library.id = session.library_id
		WHERE session.status NOT IN ('revoked', 'failed')
			AND session.activity_kind IN ('started', 'progress')
			AND session.activity_occurred_at IS NOT NULL
			AND session.activity_occurred_at::timestamptz >= $1
			AND session.expires_at::timestamptz > $2`+owner+`
		ORDER BY session.activity_occurred_at::timestamptz DESC, session.id DESC
		LIMIT $3`, args...)
	if err != nil {
		return nil, fmt.Errorf("list bloem live sessions: %w", err)
	}
	defer rows.Close()
	items := []LiveSession{}
	for rows.Next() {
		var item LiveSession
		var createdAt, occurredAt string
		if err := rows.Scan(&item.SessionID, &item.AccountDigest, &item.DisplayName, &item.Email,
			&item.LibraryID, &item.LibraryName, &item.SceneID, &item.SceneTitle, &item.Kind, &item.Intent,
			&item.Executor, &item.ExecutorDevice, &item.ClientIP, &item.DeviceLabel, &item.PositionMS,
			&item.DurationMS, &item.Width, &item.Height, &item.Bitrate, &createdAt, &occurredAt); err != nil {
			return nil, fmt.Errorf("scan bloem live session: %w", err)
		}
		if item.StartedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
			return nil, fmt.Errorf("parse playback session created_at: %w", err)
		}
		if item.LastActivityAt, err = time.Parse(time.RFC3339Nano, occurredAt); err != nil {
			return nil, fmt.Errorf("parse playback session activity_occurred_at: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bloem live sessions: %w", err)
	}
	return items, nil
}

// ListHistory returns one page of viewings, newest last activity first
// (ties by id, descending), keyset-paged by an opaque cursor.
func (s *Store) ListHistory(ctx context.Context, filter HistoryFilter) (HistoryPage, error) {
	return historyPage(ctx, s.db, filter)
}

// historyPage is ListHistory on q.
func historyPage(ctx context.Context, q querier, filter HistoryFilter) (HistoryPage, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = historyDefaultLimit
	}
	limit = min(limit, historyMaxLimit)

	var where []string
	var args []any
	add := func(condition string, values ...any) {
		for _, value := range values {
			args = append(args, value)
			condition = strings.Replace(condition, "?", fmt.Sprintf("$%d", len(args)), 1)
		}
		where = append(where, condition)
	}
	if filter.Cursor != "" {
		at, id, err := decodeCursor(filter.Cursor)
		if err != nil {
			return HistoryPage{}, err
		}
		add("(play.last_activity_at, play.id) < (?, ?)", at, id)
	}
	if filter.AccountDigest != "" {
		add("play.account_digest = ?", filter.AccountDigest)
	}
	if filter.LibraryID != "" {
		add("play.library_id = ?", filter.LibraryID)
	}
	if filter.SceneID != "" {
		add("play.scene_id = ?", filter.SceneID)
	}
	if filter.Intent != "" {
		add("play.intent = ?", filter.Intent)
	}
	if query := strings.TrimSpace(filter.Query); query != "" {
		add(`scene.title ILIKE ? ESCAPE '\'`, "%"+escapeLike(query)+"%")
	}
	if filter.Completed != nil {
		add("play.completed = ?", *filter.Completed)
	}
	if filter.From != nil {
		add("play.last_activity_at >= ?", filter.From.UTC())
	}
	if filter.To != nil {
		add("play.last_activity_at < ?", filter.To.UTC())
	}
	condition := ""
	if len(where) > 0 {
		condition = "WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit+1)

	rows, err := q.QueryContext(ctx, `SELECT play.id, play.account_digest,
		COALESCE(profile.display_name, ''), COALESCE(profile.email, ''),
		play.library_id, COALESCE(library.name, ''), play.scene_id, COALESCE(scene.title, ''),
		play.intent, play.executor, play.executor_device, play.client_ip, play.device_label,
		play.started_at, play.last_activity_at, play.ended_at, play.watched_ms, play.furthest_position_ms,
		play.duration_ms, play.completed, play.width, play.height, play.bitrate,
		(SELECT COUNT(*) FROM bloem_play_log_sessions link WHERE link.play_id = play.id)
		FROM bloem_play_log play
		LEFT JOIN bloem_account_profiles profile ON profile.account_digest = play.account_digest
		LEFT JOIN scenes scene ON scene.id = play.scene_id
		LEFT JOIN libraries library ON library.id = play.library_id
		`+condition+`
		ORDER BY play.last_activity_at DESC, play.id DESC
		LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return HistoryPage{}, fmt.Errorf("list bloem play history: %w", err)
	}
	defer rows.Close()
	page := HistoryPage{Items: []HistoryEntry{}}
	for rows.Next() {
		var item HistoryEntry
		var ended sql.NullTime
		if err := rows.Scan(&item.ID, &item.AccountDigest, &item.DisplayName, &item.Email, &item.LibraryID,
			&item.LibraryName, &item.SceneID, &item.SceneTitle, &item.Intent, &item.Executor,
			&item.ExecutorDevice, &item.ClientIP, &item.DeviceLabel, &item.StartedAt, &item.LastActivityAt,
			&ended, &item.WatchedMS, &item.FurthestPositionMS, &item.DurationMS, &item.Completed, &item.Width,
			&item.Height, &item.Bitrate, &item.SessionCount); err != nil {
			return HistoryPage{}, fmt.Errorf("scan bloem play history: %w", err)
		}
		item.StartedAt, item.LastActivityAt = item.StartedAt.UTC(), item.LastActivityAt.UTC()
		if ended.Valid {
			value := ended.Time.UTC()
			item.EndedAt = &value
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, fmt.Errorf("list bloem play history: %w", err)
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(last.LastActivityAt, last.ID)
	}
	return page, nil
}

// encodeCursor is base64url (unpadded) of "<RFC3339Nano>|<id>".
func encodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(cursor, "="))
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	stamp, id, found := strings.Cut(string(raw), "|")
	if !found || id == "" {
		return time.Time{}, "", ErrInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return at.UTC(), id, nil
}

// escapeLike makes value match literally inside an ILIKE pattern with
// ESCAPE '\'.
func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// ListAccounts returns every account with a profile or a play log row:
// named accounts first by display name, then by email (case-insensitive),
// then accounts known only by digest.
func (s *Store) ListAccounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `WITH played AS (
			SELECT account_digest, MAX(last_activity_at) AS last_played_at
			FROM bloem_play_log GROUP BY account_digest
		)
		SELECT digest, display_name, email, last_played_at FROM (
			SELECT COALESCE(profile.account_digest, played.account_digest) AS digest,
				COALESCE(profile.display_name, '') AS display_name, COALESCE(profile.email, '') AS email,
				played.last_played_at
			FROM bloem_account_profiles profile
			FULL OUTER JOIN played ON played.account_digest = profile.account_digest
		) account
		ORDER BY display_name = '', lower(display_name), email = '', lower(email), digest`)
	if err != nil {
		return nil, fmt.Errorf("list bloem accounts: %w", err)
	}
	defer rows.Close()
	accounts := []Account{}
	for rows.Next() {
		var account Account
		var played sql.NullTime
		if err := rows.Scan(&account.AccountDigest, &account.DisplayName, &account.Email, &played); err != nil {
			return nil, fmt.Errorf("scan bloem account: %w", err)
		}
		if played.Valid {
			value := played.Time.UTC()
			account.LastPlayedAt = &value
		}
		accounts = append(accounts, account)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list bloem accounts: %w", err)
	}
	return accounts, nil
}

// Purge deletes play log rows whose last activity is before playLogBefore
// (their session links go with them) and session context rows created
// before contextBefore, in one transaction. It returns the number of play
// log rows deleted.
func (s *Store) Purge(ctx context.Context, playLogBefore, contextBefore time.Time) (removed int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin bloem purge: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	result, err := tx.ExecContext(ctx, `DELETE FROM bloem_play_log WHERE last_activity_at < $1`, playLogBefore)
	if err != nil {
		return 0, fmt.Errorf("purge bloem play log: %w", err)
	}
	if removed, err = result.RowsAffected(); err != nil {
		return 0, fmt.Errorf("purge bloem play log: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM bloem_playback_session_context WHERE created_at < $1`,
		contextBefore); err != nil {
		return 0, fmt.Errorf("purge bloem session context: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit bloem purge: %w", err)
	}
	return removed, nil
}

// RunRetention purges play log rows older than days (DefaultRetentionDays
// when days is not positive) and session context older than 7 days, once
// at start and then every 24 h, until ctx ends. Failures are logged and
// retried on the next run. logger may be nil.
func RunRetention(ctx context.Context, store *Store, days int, logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if days <= 0 {
		days = DefaultRetentionDays
	}
	purge := func() {
		now := store.now()
		removed, err := store.Purge(ctx, now.AddDate(0, 0, -days), now.Add(-contextRetention))
		switch {
		case err != nil && ctx.Err() == nil:
			logger.Warn("bloem play log retention failed", "error", err)
		case removed > 0:
			logger.Info("bloem play log retention purged viewings", "rows", removed, "retention_days", days)
		}
	}
	purge()
	ticker := time.NewTicker(retentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purge()
		}
	}
}
