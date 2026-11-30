package activity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// insightsTopLimit is how many titles and people Insights ranks.
const insightsTopLimit = 10

// ErrInvalidInsightsRange reports an Insights query whose To is not after
// its From.
var ErrInvalidInsightsRange = errors.New("bloem insights range: to must be after from")

// ErrUnknownInsightsTimeZone reports an Insights query whose Location Go
// loaded but PostgreSQL does not know by that name (its zone data differs, or
// the location was not loaded from a zone name).
var ErrUnknownInsightsTimeZone = errors.New("bloem insights: time zone unknown to the database")

// InsightsQuery selects the viewings Insights aggregates: those that overlap
// [From, To), in one library when LibraryID is set. Location names the time
// zone of the day and hour buckets; nil means UTC. It must come from
// time.LoadLocation (PostgreSQL buckets by its name).
type InsightsQuery struct {
	From, To  time.Time
	LibraryID string
	Location  *time.Location
}

// Insights summarises the play log over a range. Each viewing counts once,
// with its whole watched time, in the day and hour of the later of its start
// and the range's start, in the query's Location.
type Insights struct {
	// Plays counts viewings; Viewers the distinct accounts among them.
	Plays, Viewers int
	WatchedMS      int64
	// CompletionRate is completed viewings ÷ viewings with a known duration,
	// from 0 to 1; 0 when no viewing has a duration.
	CompletionRate float64
	// PeakConcurrent is the most viewings overlapping at one instant, a
	// viewing spanning [started_at, ended_at or else last_activity_at] cut to
	// the range; PeakAt is the first instant it was reached, nil when the
	// range has no viewing.
	PeakConcurrent int
	PeakAt         *time.Time
	// Days lists every calendar day the range touches, in order, zeros
	// included; Hours the 24 hours of the day.
	Days  []InsightsDay
	Hours [24]InsightsHour
	// TopTitles holds the 10 most played scenes (ties by watched time);
	// TopPeople the 10 accounts with the most watched time (ties by plays).
	TopTitles []InsightsTitle
	TopPeople []InsightsPerson
	Delivery  InsightsDelivery
	// Libraries lists every library with a viewing, most played first.
	Libraries []InsightsLibrary
}

// InsightsDay is one calendar day, Date as YYYY-MM-DD in the query's
// Location.
type InsightsDay struct {
	Date      string
	Plays     int
	WatchedMS int64
}

// InsightsHour is one hour of the day (0–23) in the query's Location.
type InsightsHour struct{ Hour, Plays int }

// InsightsTitle is one scene's viewings. Names are empty when the scene or
// library is gone.
type InsightsTitle struct {
	SceneID, SceneTitle, LibraryID, LibraryName string
	Plays                                       int
	WatchedMS                                   int64
}

// InsightsPerson is one account's viewings. Names are empty when the account
// has no profile.
type InsightsPerson struct {
	AccountDigest, DisplayName, Email string
	Plays                             int
	WatchedMS                         int64
}

// InsightsDelivery counts viewings by their (latest) delivery. TranscodeGPU
// counts transcodes whose executor is neither software nor empty and
// TranscodeSoftware those on software; a transcode with no recorded executor
// is in neither, so Transcode - TranscodeGPU - TranscodeSoftware is unknown.
type InsightsDelivery struct{ Direct, Remux, Transcode, TranscodeGPU, TranscodeSoftware int }

// InsightsLibrary is one library's viewings.
type InsightsLibrary struct {
	LibraryID, LibraryName string
	Plays                  int
	WatchedMS              int64
}

// Insights aggregates the viewings that overlap [query.From, query.To).
//
// Range rule: a viewing overlaps when it started before To and its last
// activity is at or after From. That is the bloem_play_log_recent_idx (or,
// with a library, bloem_play_log_library_idx) range scan on
// last_activity_at. The one viewing it can miss is a paused one whose
// ended_at (an admin Stop or a policy revoke) falls after From while its
// last report was before From: nothing was watched in the range.
//
// All reads run in one read-only repeatable-read transaction, so the parts
// agree with each other.
func (s *Store) Insights(ctx context.Context, query InsightsQuery) (result Insights, err error) {
	if !query.To.After(query.From) {
		return Insights{}, ErrInvalidInsightsRange
	}
	location := query.Location
	if location == nil {
		location = time.UTC
	}
	from, to := query.From.UTC(), query.To.UTC()

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Insights{}, fmt.Errorf("begin bloem insights: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// PostgreSQL buckets by the zone's name: ask it first, so a zone it does
	// not know is the caller's mistake whatever the range holds.
	var probe time.Time
	if err := tx.QueryRowContext(ctx, `SELECT now() AT TIME ZONE $1::text`,
		location.String()).Scan(&probe); err != nil {
		var pgErr *pgconn.PgError
		// Class 22 (data exception): invalid_parameter_value, "time zone ...
		// not recognized".
		if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "22") {
			return Insights{}, ErrUnknownInsightsTimeZone
		}
		return Insights{}, fmt.Errorf("bloem insights time zone: %w", err)
	}

	// $1 from, $2 to and, when filtering, $3 the library. Each statement
	// selects from this CTE; its own parameters follow (see param).
	viewings := `WITH play AS (
			SELECT * FROM bloem_play_log WHERE last_activity_at >= $1 AND started_at < $2`
	args := []any{from, to}
	if query.LibraryID != "" {
		viewings += ` AND library_id = $3`
		args = append(args, query.LibraryID)
	}
	viewings += `) `
	q := insightsStatement{tx: tx, viewings: viewings, args: args}

	result = Insights{Days: insightsDays(from, to, location), TopTitles: []InsightsTitle{},
		TopPeople: []InsightsPerson{}, Libraries: []InsightsLibrary{}}
	for hour := range result.Hours {
		result.Hours[hour].Hour = hour
	}

	var completed, withDuration int
	if err := q.tx.QueryRowContext(ctx, q.viewings+`SELECT COUNT(*), COUNT(DISTINCT account_digest),
		COALESCE(SUM(watched_ms), 0)::bigint, COUNT(*) FILTER (WHERE completed), COUNT(*) FILTER (WHERE duration_ms > 0),
		COUNT(*) FILTER (WHERE intent = 'direct'), COUNT(*) FILTER (WHERE intent = 'remux'),
		COUNT(*) FILTER (WHERE intent = 'transcode'),
		COUNT(*) FILTER (WHERE intent = 'transcode' AND executor NOT IN ('software', '')),
		COUNT(*) FILTER (WHERE intent = 'transcode' AND executor = 'software')
		FROM play`, q.args...).Scan(&result.Plays, &result.Viewers, &result.WatchedMS, &completed, &withDuration,
		&result.Delivery.Direct, &result.Delivery.Remux, &result.Delivery.Transcode, &result.Delivery.TranscodeGPU,
		&result.Delivery.TranscodeSoftware); err != nil {
		return Insights{}, fmt.Errorf("bloem insights totals: %w", err)
	}
	if withDuration > 0 {
		result.CompletionRate = float64(completed) / float64(withDuration)
	}
	if result.Plays == 0 {
		return result, nil
	}

	if err := q.buckets(ctx, location, &result); err != nil {
		return Insights{}, err
	}
	if err := q.peak(ctx, &result); err != nil {
		return Insights{}, err
	}
	if err := q.rankings(ctx, &result); err != nil {
		return Insights{}, err
	}
	return result, nil
}

// insightsDays lists every calendar day in location that [from, to)
// touches: from's day up to and including the day of to's last instant.
// AddDate keeps local midnights across daylight saving changes.
func insightsDays(from, to time.Time, location *time.Location) []InsightsDay {
	first, last := from.In(location), to.Add(-time.Nanosecond).In(location)
	day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, location)
	end := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, location)
	var days []InsightsDay
	for ; !day.After(end); day = day.AddDate(0, 0, 1) {
		days = append(days, InsightsDay{Date: day.Format(time.DateOnly)})
	}
	return days
}

// insightsStatement runs statements over one Insights query's viewings:
// the play CTE and its arguments.
type insightsStatement struct {
	tx       *sql.Tx
	viewings string
	args     []any
}

// with returns the arguments with extra appended, and the placeholder of
// each extra one, in order.
func (q insightsStatement) with(extra ...any) ([]any, []string) {
	args := append(append([]any{}, q.args...), extra...)
	var placeholders []string
	for i := range extra {
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(q.args)+i+1))
	}
	return args, placeholders
}

// buckets counts viewings per day and hour in location (PostgreSQL reads
// the IANA zone by name). A viewing that started before the range counts at
// the range's start, so every bucket lies inside Days.
func (q insightsStatement) buckets(ctx context.Context, location *time.Location, result *Insights) error {
	args, p := q.with(location.String())
	rows, err := q.tx.QueryContext(ctx, q.viewings+`, bucket AS (
			SELECT GREATEST(started_at, $1) AT TIME ZONE `+p[0]+`::text AS local_at, watched_ms FROM play
		)
		SELECT to_char(local_at, 'YYYY-MM-DD'), EXTRACT(HOUR FROM local_at)::int, COUNT(*),
			SUM(watched_ms)::bigint
		FROM bucket GROUP BY 1, 2`, args...)
	if err != nil {
		return fmt.Errorf("bloem insights buckets: %w", err)
	}
	defer rows.Close()
	index := make(map[string]int, len(result.Days))
	for i, day := range result.Days {
		index[day.Date] = i
	}
	for rows.Next() {
		var date string
		var hour, plays int
		var watched int64
		if err := rows.Scan(&date, &hour, &plays, &watched); err != nil {
			return fmt.Errorf("scan bloem insights bucket: %w", err)
		}
		// Go and PostgreSQL read the same IANA zone; a bucket outside Days
		// could only come from differing zone data, and is left out.
		if i, ok := index[date]; ok {
			result.Days[i].Plays += plays
			result.Days[i].WatchedMS += watched
		}
		if hour >= 0 && hour < len(result.Hours) {
			result.Hours[hour].Plays += plays
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("bloem insights buckets: %w", err)
	}
	return nil
}

// peak sweeps the viewings' start (+1) and end (−1) events, each span
// cut to the range, in time order. At one instant starts come before ends:
// the span is closed, so a viewing with a single report still counts once.
// The highest running sum, first reached, is the peak.
func (q insightsStatement) peak(ctx context.Context, result *Insights) error {
	var peakAt time.Time
	if err := q.tx.QueryRowContext(ctx, q.viewings+`, span AS (
			SELECT GREATEST(started_at, $1) AS starts,
				GREATEST(LEAST(COALESCE(ended_at, last_activity_at), $2), started_at, $1) AS ends
			FROM play
		), event AS (
			SELECT starts AS at, 1 AS delta FROM span
			UNION ALL SELECT ends, -1 FROM span
		), running AS (
			SELECT at, SUM(delta) OVER (ORDER BY at, delta DESC ROWS UNBOUNDED PRECEDING) AS concurrent FROM event
		)
		SELECT concurrent, at FROM running ORDER BY concurrent DESC, at LIMIT 1`, q.args...).
		Scan(&result.PeakConcurrent, &peakAt); err != nil {
		return fmt.Errorf("bloem insights peak: %w", err)
	}
	peakAt = peakAt.UTC()
	result.PeakAt = &peakAt
	return nil
}

// rankings fills the top titles and people and the per-library totals, with
// names joined from upstream's scenes and libraries and Bloem's profiles.
func (q insightsStatement) rankings(ctx context.Context, result *Insights) error {
	args, p := q.with(insightsTopLimit)
	rows, err := q.tx.QueryContext(ctx, q.viewings+`, title AS (
			SELECT scene_id, library_id, COUNT(*) AS plays, SUM(watched_ms)::bigint AS watched FROM play
			GROUP BY scene_id, library_id
		)
		SELECT title.scene_id, COALESCE(scene.title, ''), title.library_id, COALESCE(library.name, ''),
			title.plays, title.watched
		FROM title
		LEFT JOIN scenes scene ON scene.id = title.scene_id
		LEFT JOIN libraries library ON library.id = title.library_id
		ORDER BY title.plays DESC, title.watched DESC, title.scene_id
		LIMIT `+p[0], args...)
	if err != nil {
		return fmt.Errorf("bloem insights titles: %w", err)
	}
	for rows.Next() {
		var item InsightsTitle
		if err := rows.Scan(&item.SceneID, &item.SceneTitle, &item.LibraryID, &item.LibraryName, &item.Plays,
			&item.WatchedMS); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan bloem insights title: %w", err)
		}
		result.TopTitles = append(result.TopTitles, item)
	}
	if err := closeRows(rows); err != nil {
		return fmt.Errorf("bloem insights titles: %w", err)
	}

	rows, err = q.tx.QueryContext(ctx, q.viewings+`, person AS (
			SELECT account_digest, COUNT(*) AS plays, SUM(watched_ms)::bigint AS watched FROM play
			GROUP BY account_digest
		)
		SELECT person.account_digest, COALESCE(profile.display_name, ''), COALESCE(profile.email, ''),
			person.plays, person.watched
		FROM person
		LEFT JOIN bloem_account_profiles profile ON profile.account_digest = person.account_digest
		ORDER BY person.watched DESC, person.plays DESC, person.account_digest
		LIMIT `+p[0], args...)
	if err != nil {
		return fmt.Errorf("bloem insights people: %w", err)
	}
	for rows.Next() {
		var item InsightsPerson
		if err := rows.Scan(&item.AccountDigest, &item.DisplayName, &item.Email, &item.Plays,
			&item.WatchedMS); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan bloem insights person: %w", err)
		}
		result.TopPeople = append(result.TopPeople, item)
	}
	if err := closeRows(rows); err != nil {
		return fmt.Errorf("bloem insights people: %w", err)
	}

	rows, err = q.tx.QueryContext(ctx, q.viewings+`, per_library AS (
			SELECT library_id, COUNT(*) AS plays, SUM(watched_ms)::bigint AS watched FROM play
			GROUP BY library_id
		)
		SELECT per_library.library_id, COALESCE(library.name, ''), per_library.plays, per_library.watched
		FROM per_library
		LEFT JOIN libraries library ON library.id = per_library.library_id
		ORDER BY per_library.plays DESC, per_library.watched DESC, per_library.library_id`, q.args...)
	if err != nil {
		return fmt.Errorf("bloem insights libraries: %w", err)
	}
	for rows.Next() {
		var item InsightsLibrary
		if err := rows.Scan(&item.LibraryID, &item.LibraryName, &item.Plays, &item.WatchedMS); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan bloem insights library: %w", err)
		}
		result.Libraries = append(result.Libraries, item)
	}
	if err := closeRows(rows); err != nil {
		return fmt.Errorf("bloem insights libraries: %w", err)
	}
	return nil
}

// closeRows closes rows and returns the iteration error, if any.
func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}
