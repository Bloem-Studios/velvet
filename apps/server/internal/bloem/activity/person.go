package activity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// personRecentLimit is how many viewings PersonDetail lists as recent.
const personRecentLimit = 20

// personSeenLimit caps the devices and the addresses PersonDetail lists: the most recently seen first.
const personSeenLimit = 25

// ErrPersonNotFound reports an account digest with neither a profile nor a
// play log row.
var ErrPersonNotFound = errors.New("bloem person not found")

// PersonDetail is one account's activity over the whole retained play log.
// Names are empty when the account has pushed no profile. The lists are
// never nil.
type PersonDetail struct {
	AccountDigest, DisplayName, Email string
	// Plays counts the account's viewings; WatchedMS sums their watch time.
	Plays     int
	WatchedMS int64
	// CompletionRate is completed viewings ÷ viewings with a known duration,
	// from 0 to 1; 0 when no viewing has a duration.
	CompletionRate float64
	// FirstPlayedAt is the earliest viewing's start, LastPlayedAt the latest
	// last activity; both nil without viewings.
	FirstPlayedAt, LastPlayedAt *time.Time
	// Live is the account's sessions playing now, as Now Playing lists them.
	Live []LiveSession
	// Recent is the account's last 20 viewings, as History lists them.
	Recent []HistoryEntry
	// Devices and Addresses group the viewings by device label and client
	// address, most recently seen first. Viewings without one (not through
	// the web gateway) are not listed.
	Devices   []PersonDevice
	Addresses []PersonAddress
}

// PersonDevice is one device label (e.g. "Firefox on Linux") an account
// watched on: how many viewings, the first one's start and the last one's
// last activity.
type PersonDevice struct {
	Label               string
	Plays               int
	FirstSeen, LastSeen time.Time
}

// PersonAddress is one client address (an address or IPv6 /64) an account
// watched from, counted like PersonDevice.
type PersonAddress struct {
	IP                  string
	Plays               int
	FirstSeen, LastSeen time.Time
}

// PersonDetail returns one account's totals, live sessions, recent
// viewings, devices and addresses, read in one read-only repeatable-read
// snapshot. Live and Recent are Now Playing's and History's own queries
// narrowed to the account. It returns ErrPersonNotFound when the digest has
// neither a profile nor a play log row.
func (s *Store) PersonDetail(ctx context.Context, accountDigest string) (PersonDetail, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return PersonDetail{}, fmt.Errorf("begin bloem person: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	person := PersonDetail{AccountDigest: accountDigest, Live: []LiveSession{}, Recent: []HistoryEntry{},
		Devices: []PersonDevice{}, Addresses: []PersonAddress{}}
	profiled := true
	err = tx.QueryRowContext(ctx, `SELECT display_name, email FROM bloem_account_profiles
		WHERE account_digest = $1`, accountDigest).Scan(&person.DisplayName, &person.Email)
	if errors.Is(err, sql.ErrNoRows) {
		profiled = false
	} else if err != nil {
		return PersonDetail{}, fmt.Errorf("bloem person profile: %w", err)
	}

	var completed, withDuration int
	var first, last sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(watched_ms), 0)::bigint,
		COUNT(*) FILTER (WHERE completed), COUNT(*) FILTER (WHERE duration_ms > 0),
		MIN(started_at), MAX(last_activity_at)
		FROM bloem_play_log WHERE account_digest = $1`, accountDigest).Scan(&person.Plays, &person.WatchedMS,
		&completed, &withDuration, &first, &last); err != nil {
		return PersonDetail{}, fmt.Errorf("bloem person totals: %w", err)
	}
	if !profiled && person.Plays == 0 {
		return PersonDetail{}, ErrPersonNotFound
	}
	if withDuration > 0 {
		person.CompletionRate = float64(completed) / float64(withDuration)
	}
	if first.Valid {
		value := first.Time.UTC()
		person.FirstPlayedAt = &value
	}
	if last.Valid {
		value := last.Time.UTC()
		person.LastPlayedAt = &value
	}

	if person.Live, err = s.listLive(ctx, tx, accountDigest); err != nil {
		return PersonDetail{}, err
	}
	if person.Plays == 0 {
		return person, nil
	}
	recent, err := historyPage(ctx, tx, HistoryFilter{AccountDigest: accountDigest, Limit: personRecentLimit})
	if err != nil {
		return PersonDetail{}, err
	}
	person.Recent = recent.Items

	if err := personSeen(ctx, tx, accountDigest, "device_label", func(key string, plays int, first,
		last time.Time) {
		person.Devices = append(person.Devices, PersonDevice{Label: key, Plays: plays, FirstSeen: first,
			LastSeen: last})
	}); err != nil {
		return PersonDetail{}, err
	}
	if err := personSeen(ctx, tx, accountDigest, "client_ip", func(key string, plays int, first, last time.Time) {
		person.Addresses = append(person.Addresses, PersonAddress{IP: key, Plays: plays, FirstSeen: first,
			LastSeen: last})
	}); err != nil {
		return PersonDetail{}, err
	}
	return person, nil
}

// personSeen groups an account's viewings by column (device_label or
// client_ip; a constant, never input), skipping empty values, most recently
// seen first (ties by plays, then the value), and hands each group to add.
func personSeen(ctx context.Context, tx *sql.Tx, accountDigest, column string,
	add func(key string, plays int, first, last time.Time)) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+column+`, COUNT(*), MIN(started_at), MAX(last_activity_at)
		FROM bloem_play_log WHERE account_digest = $1 AND `+column+` <> ''
		GROUP BY `+column+`
		ORDER BY MAX(last_activity_at) DESC, COUNT(*) DESC, `+column+` LIMIT $2`, accountDigest, personSeenLimit)
	if err != nil {
		return fmt.Errorf("bloem person %s: %w", column, err)
	}
	for rows.Next() {
		var key string
		var plays int
		var first, last time.Time
		if err := rows.Scan(&key, &plays, &first, &last); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan bloem person %s: %w", column, err)
		}
		add(key, plays, first.UTC(), last.UTC())
	}
	if err := closeRows(rows); err != nil {
		return fmt.Errorf("bloem person %s: %w", column, err)
	}
	return nil
}
