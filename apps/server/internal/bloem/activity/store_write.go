package activity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// joinWindow is how long after a viewing's last activity a new playback
	// session for the same account and scene still joins it.
	joinWindow = 30 * time.Minute
	// watchSlackMS is the allowance on top of elapsed wall time × rate that
	// one report may add, for report jitter.
	watchSlackMS = 5000
	// profileFieldMax caps each profile field, in characters.
	profileFieldMax = 200
)

// ErrInvalidEvent reports an activity event or session the store cannot
// record (no session id, scene or account, or an unknown kind).
var ErrInvalidEvent = errors.New("invalid bloem activity event")

// RecordSessionStart stores (or replaces) the delivery, IP and device of a
// playback session, keyed by session id. The device label is derived from
// the User-Agent. The play row copies these when the session reports.
func (s *Store) RecordSessionStart(ctx context.Context, start SessionStart) error {
	if strings.TrimSpace(start.SessionID) == "" {
		return fmt.Errorf("%w: session id is empty", ErrInvalidEvent)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO bloem_playback_session_context (session_id, account_digest,
		library_id, scene_id, client_ip, user_agent, device_label, intent, executor, executor_device, width,
		height, bitrate, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (session_id) DO UPDATE SET account_digest = EXCLUDED.account_digest,
			library_id = EXCLUDED.library_id, scene_id = EXCLUDED.scene_id, client_ip = EXCLUDED.client_ip,
			user_agent = EXCLUDED.user_agent, device_label = EXCLUDED.device_label, intent = EXCLUDED.intent,
			executor = EXCLUDED.executor, executor_device = EXCLUDED.executor_device, width = EXCLUDED.width,
			height = EXCLUDED.height, bitrate = EXCLUDED.bitrate`,
		start.SessionID, start.AccountDigest, start.LibraryID, start.SceneID, start.ClientIP, start.UserAgent,
		DeviceLabel(start.UserAgent), start.Intent, start.Executor, start.ExecutorDevice, start.Width,
		start.Height, start.Bitrate, s.now())
	if err != nil {
		return fmt.Errorf("record bloem session context: %w", err)
	}
	return nil
}

// sessionContext is a bloem_playback_session_context row.
type sessionContext struct {
	clientIP, userAgent, deviceLabel string
	intent, executor, executorDevice string
	width, height                    int
	bitrate                          int64
}

// sessionLink is a bloem_play_log_sessions row: the play row a session
// feeds and the last event it applied.
type sessionLink struct {
	playID       string
	lastKind     string
	lastPosition int64
	lastEventAt  sql.NullTime
}

// playState is the part of a bloem_play_log row the watch-time math reads.
type playState struct {
	startedAt, lastActivityAt time.Time
	watchedMS, furthestMS     int64
	durationMS                int64
}

// RecordActivity applies one player activity report to the play log, in one
// transaction. The session's first event links it to a viewing: the newest
// play row for the same account and scene active within the last 30 minutes,
// or a new row. Each later event adds watched time per the formula in
// watchedDelta. An event no newer than the last one the session applied
// (a replay or a late retry) changes nothing.
func (s *Store) RecordActivity(ctx context.Context, event ActivityEvent) (err error) {
	if strings.TrimSpace(event.SessionID) == "" || strings.TrimSpace(event.AccountDigest) == "" ||
		strings.TrimSpace(event.SceneID) == "" {
		return fmt.Errorf("%w: session, account and scene are required", ErrInvalidEvent)
	}
	if event.Kind != "started" && event.Kind != "progress" && event.Kind != "stopped" {
		return fmt.Errorf("%w: kind %q", ErrInvalidEvent, event.Kind)
	}
	occurred := event.OccurredAt
	if occurred.IsZero() {
		occurred = s.now()
	}
	// PostgreSQL keeps microseconds; compare what it will store.
	occurred = occurred.UTC().Truncate(time.Microsecond)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin bloem activity: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// Serialize every event of one (account, scene): two sessions of the
	// same viewing must not both create a row, and their increments must
	// not race. Held to the end of the transaction.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"bloem-play-log\x1f"+event.AccountDigest+"\x1f"+event.SceneID); err != nil {
		return fmt.Errorf("lock bloem viewing: %w", err)
	}

	link, linked, err := lookupLink(ctx, tx, event.SessionID)
	if err != nil {
		return err
	}
	var delta int64
	if linked {
		if link.lastEventAt.Valid {
			last := link.lastEventAt.Time
			if occurred.Before(last) ||
				(occurred.Equal(last) && event.Kind == link.lastKind && event.PositionMS == link.lastPosition) {
				// Replayed or out of order: already counted, or superseded.
				return tx.Commit()
			}
			delta = watchedDelta(link.lastKind, link.lastPosition, last, event, occurred)
		}
	} else {
		link.playID, err = joinableViewing(ctx, tx, event.AccountDigest, event.SceneID, occurred)
		if err != nil {
			return err
		}
		if link.playID == "" {
			if err := tx.QueryRowContext(ctx, `INSERT INTO bloem_play_log (id, account_digest, library_id,
				scene_id, started_at, last_activity_at) VALUES (gen_random_uuid()::text, $1, $2, $3, $4, $4)
				RETURNING id`, event.AccountDigest, event.LibraryID, event.SceneID, occurred).Scan(&link.playID); err != nil {
				return fmt.Errorf("insert bloem play row: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bloem_play_log_sessions (session_id, play_id)
			VALUES ($1, $2)`, event.SessionID, link.playID); err != nil {
			return fmt.Errorf("link bloem session: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE bloem_play_log_sessions SET last_kind = $2,
		last_position_ms = $3, last_event_at = $4 WHERE session_id = $1`,
		event.SessionID, event.Kind, event.PositionMS, occurred); err != nil {
		return fmt.Errorf("update bloem session link: %w", err)
	}
	if err := applyToPlayRow(ctx, tx, link.playID, event, occurred, delta); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit bloem activity: %w", err)
	}
	return nil
}

// watchedDelta is the watched time one event adds after the session's
// previous applied event: clamp(position − previous position, 0,
// elapsed wall ms × rate + 5000), and only for a progress or stopped event
// following started or progress. Seeks forward are capped by the wall
// clock; paused time and seeks back add nothing.
func watchedDelta(lastKind string, lastPosition int64, lastAt time.Time, event ActivityEvent,
	occurred time.Time) int64 {
	if lastKind != "started" && lastKind != "progress" {
		return 0
	}
	if event.Kind != "progress" && event.Kind != "stopped" {
		return 0
	}
	rate := event.Rate
	if !(rate > 0 && rate <= 16) { // upstream allows 0.25-4; anything else (incl. NaN) counts as 1x
		rate = 1
	}
	elapsed := occurred.Sub(lastAt).Milliseconds()
	limit := int64(float64(elapsed)*rate) + watchSlackMS
	delta := event.PositionMS - lastPosition
	return max(0, min(delta, limit))
}

func lookupLink(ctx context.Context, tx *sql.Tx, sessionID string) (sessionLink, bool, error) {
	var link sessionLink
	err := tx.QueryRowContext(ctx, `SELECT play_id, last_kind, last_position_ms, last_event_at
		FROM bloem_play_log_sessions WHERE session_id = $1 FOR UPDATE`, sessionID).
		Scan(&link.playID, &link.lastKind, &link.lastPosition, &link.lastEventAt)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionLink{}, false, nil
	}
	if err != nil {
		return sessionLink{}, false, fmt.Errorf("read bloem session link: %w", err)
	}
	return link, true, nil
}

// joinableViewing returns the newest play row for account and scene whose
// last activity is within joinWindow before occurred, or "".
func joinableViewing(ctx context.Context, tx *sql.Tx, account, scene string, occurred time.Time) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM bloem_play_log
		WHERE account_digest = $1 AND scene_id = $2 AND last_activity_at >= $3
		ORDER BY last_activity_at DESC, id DESC LIMIT 1`,
		account, scene, occurred.Add(-joinWindow)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find bloem viewing: %w", err)
	}
	return id, nil
}

func lookupContext(ctx context.Context, tx *sql.Tx, sessionID string) (sessionContext, bool, error) {
	var c sessionContext
	err := tx.QueryRowContext(ctx, `SELECT client_ip, user_agent, device_label, intent, executor,
		executor_device, width, height, bitrate FROM bloem_playback_session_context WHERE session_id = $1`,
		sessionID).Scan(&c.clientIP, &c.userAgent, &c.deviceLabel, &c.intent, &c.executor, &c.executorDevice,
		&c.width, &c.height, &c.bitrate)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionContext{}, false, nil
	}
	if err != nil {
		return sessionContext{}, false, fmt.Errorf("read bloem session context: %w", err)
	}
	return c, true, nil
}

// applyToPlayRow folds one applied event into its play row. Position and
// ended_at follow the newest event on the row (sessions of one viewing can
// report out of step); watched time, furthest position and duration always
// accumulate. Delivery fields come from the session's context when it has
// one; IP, User-Agent and device only when the context knows them, so a
// context-less session (native app, untrusted peer) does not blank them.
// The event's executor and executor device, when it names an executor,
// override the context's: they are upstream's current values, which change
// after a GPU→software fallback. All delivery fields follow the newest event.
func applyToPlayRow(ctx context.Context, tx *sql.Tx, playID string, event ActivityEvent, occurred time.Time,
	delta int64) error {
	var row playState
	if err := tx.QueryRowContext(ctx, `SELECT started_at, last_activity_at, watched_ms, furthest_position_ms,
		duration_ms FROM bloem_play_log WHERE id = $1 FOR UPDATE`, playID).
		Scan(&row.startedAt, &row.lastActivityAt, &row.watchedMS, &row.furthestMS, &row.durationMS); err != nil {
		return fmt.Errorf("read bloem play row: %w", err)
	}
	sc, hasContext, err := lookupContext(ctx, tx, event.SessionID)
	if err != nil {
		return err
	}

	watched := row.watchedMS + delta
	furthest := max(row.furthestMS, event.PositionMS)
	duration := row.durationMS
	if event.DurationMS > 0 {
		duration = event.DurationMS
	}
	completed := duration > 0 && furthest*10 >= duration*9
	startedAt := row.startedAt
	if occurred.Before(startedAt) {
		startedAt = occurred
	}
	newest := !occurred.Before(row.lastActivityAt)
	lastActivity := row.lastActivityAt
	if newest {
		lastActivity = occurred
	}
	var endedAt any // nil clears ended_at
	if event.Kind == "stopped" {
		endedAt = occurred
	}

	if _, err := tx.ExecContext(ctx, `UPDATE bloem_play_log SET started_at = $2, last_activity_at = $3,
		watched_ms = $4, furthest_position_ms = $5, duration_ms = $6, completed = $7,
		last_position_ms = CASE WHEN $8 THEN $9 ELSE last_position_ms END,
		ended_at = CASE WHEN $8 THEN $10::timestamptz ELSE ended_at END
		WHERE id = $1`, playID, startedAt, lastActivity, watched, furthest, duration, completed,
		newest, event.PositionMS, endedAt); err != nil {
		return fmt.Errorf("update bloem play row: %w", err)
	}
	if !newest { // an older session's late event must not overwrite the newer delivery
		return nil
	}
	if hasContext {
		if _, err := tx.ExecContext(ctx, `UPDATE bloem_play_log SET intent = $2, executor = $3,
			executor_device = $4, width = $5, height = $6, bitrate = $7,
			client_ip = COALESCE(NULLIF($8, ''), client_ip),
			user_agent = COALESCE(NULLIF($9, ''), user_agent),
			device_label = COALESCE(NULLIF($10, ''), device_label)
			WHERE id = $1`, playID, sc.intent, sc.executor, sc.executorDevice, sc.width, sc.height, sc.bitrate,
			sc.clientIP, sc.userAgent, sc.deviceLabel); err != nil {
			return fmt.Errorf("copy bloem session context: %w", err)
		}
	}
	if event.Executor != "" { // the device goes with its executor: software has none
		if _, err := tx.ExecContext(ctx, `UPDATE bloem_play_log SET executor = $2, executor_device = $3
			WHERE id = $1`, playID, event.Executor, event.ExecutorDevice); err != nil {
			return fmt.Errorf("update bloem play executor: %w", err)
		}
	}
	return nil
}

// UpsertProfile stores an account's display name, email and preferred
// username. Each is trimmed and capped at 200 characters; an empty value keeps
// the stored one (a UserInfo re-check that omits a claim must not erase it).
func (s *Store) UpsertProfile(ctx context.Context, profile Profile) error {
	digest := strings.TrimSpace(profile.AccountDigest)
	if digest == "" {
		return fmt.Errorf("%w: account digest is empty", ErrInvalidEvent)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO bloem_account_profiles (account_digest, display_name, email,
		preferred_username, updated_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (account_digest) DO UPDATE SET
			display_name = COALESCE(NULLIF(EXCLUDED.display_name, ''), bloem_account_profiles.display_name),
			email = COALESCE(NULLIF(EXCLUDED.email, ''), bloem_account_profiles.email),
			preferred_username = COALESCE(NULLIF(EXCLUDED.preferred_username, ''), bloem_account_profiles.preferred_username),
			updated_at = EXCLUDED.updated_at`,
		digest, profileField(profile.DisplayName), profileField(profile.Email),
		profileField(profile.PreferredUsername), s.now())
	if err != nil {
		return fmt.Errorf("upsert bloem account profile: %w", err)
	}
	return nil
}

func profileField(value string) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= profileFieldMax {
		return value
	}
	return strings.TrimSpace(string([]rune(value)[:profileFieldMax]))
}

// EndSession closes the viewing a revoked session feeds (ended_at = now),
// but only when that session is the viewing's newest and the viewing is not
// already closed. A session with no play row is not an error. A later event
// on the viewing reopens it.
//
// Newest means the session's last applied event is at or after the play
// row's last_activity_at (link.last_event_at >= play.last_activity_at).
// last_activity_at is the newest event any linked session applied, so no
// other session has reported later; on a tie each tied session counts as
// newest. The web player revokes the session it replaces (on a seek or
// source change, and after 30 s idle) while the viewing goes on in a newer
// one, so revoking a superseded session leaves the viewing open. The admin
// Stop and the policy revoke act on the session being played, which is the
// newest, so they still end it. If a replacement is revoked before its
// successor's first report the viewing ends and that report reopens it.
func (s *Store) EndSession(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE bloem_play_log play SET ended_at = $2
		FROM bloem_play_log_sessions link
		WHERE link.session_id = $1 AND play.id = link.play_id AND play.ended_at IS NULL
			AND link.last_event_at IS NOT NULL AND link.last_event_at >= play.last_activity_at`,
		sessionID, s.now())
	if err != nil {
		return fmt.Errorf("end bloem session: %w", err)
	}
	return nil
}
