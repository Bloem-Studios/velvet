package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

var ErrInvalidJourneyTiming = errors.New("invalid journey timing sample")

// JourneyTimingMinimumSamples is the smallest group that reports percentiles.
// Smaller groups report only their count so a single device cannot be profiled.
const JourneyTimingMinimumSamples = 5

const maxJourneyTimingMS = 600_000

// JourneyTimingSample is one client-measured journey duration. It deliberately
// carries no identity, catalog, network, or path information.
type JourneyTimingSample struct {
	Journey    string
	Platform   string
	Build      string
	DurationMS float64
	ServerMS   *float64
}

// JourneyTimingGroup summarizes one journey and platform. Percentiles are nil
// when Count is below JourneyTimingMinimumSamples.
type JourneyTimingGroup struct {
	Journey     string
	Platform    string
	Count       int
	P50MS       *float64
	P75MS       *float64
	P95MS       *float64
	ServerP75MS *float64
}

// RecordJourneyTimingSamples appends samples atomically with minute-precision
// receipt time.
func (database *Database) RecordJourneyTimingSamples(ctx context.Context, samples []JourneyTimingSample,
	recordedAt time.Time) error {
	if len(samples) == 0 || len(samples) > 50 || recordedAt.IsZero() {
		return ErrInvalidJourneyTiming
	}
	for _, sample := range samples {
		if !validJourneyTimingSample(sample) {
			return ErrInvalidJourneyTiming
		}
	}
	recorded := formatTime(recordedAt.UTC().Truncate(time.Minute))
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin journey timing write: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	statement, err := transaction.PrepareContext(ctx, database.bind(`INSERT INTO performance_journey_samples
		(id, journey, platform, build, duration_ms, server_ms, recorded_at) VALUES (?, ?, ?, ?, ?, ?, ?)`))
	if err != nil {
		return fmt.Errorf("prepare journey timing write: %w", err)
	}
	defer statement.Close()
	for _, sample := range samples {
		id, err := newUUID()
		if err != nil {
			return fmt.Errorf("create journey timing identifier: %w", err)
		}
		var serverMS any
		if sample.ServerMS != nil {
			serverMS = *sample.ServerMS
		}
		if _, err := statement.ExecContext(ctx, id, sample.Journey, sample.Platform, sample.Build,
			sample.DurationMS, serverMS, recorded); err != nil {
			return fmt.Errorf("record journey timing: %w", err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit journey timing write: %w", err)
	}
	return nil
}

// SummarizeJourneyTimings returns nearest-rank p50/p75/p95 per journey and
// platform for samples recorded at or after since, sorted by journey then
// platform. Rows are streamed in duration order, so memory is bounded by the
// number of groups rather than the number of samples.
func (database *Database) SummarizeJourneyTimings(ctx context.Context, since time.Time) ([]JourneyTimingGroup, error) {
	if since.IsZero() {
		return nil, ErrInvalidJourneyTiming
	}
	cutoff := formatTime(since.UTC().Truncate(time.Minute))
	type groupKey struct{ journey, platform string }
	type groupState struct {
		group               *JourneyTimingGroup
		serverCount         int
		seen, serverSeen    int
		ranks               [3]int
		serverRank          int
		durations           [3]*float64
		serverP75           *float64
		percentilesComputed bool
	}
	groups := map[groupKey]*groupState{}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT journey, platform, COUNT(*), COUNT(server_ms)
		FROM performance_journey_samples WHERE recorded_at >= ? GROUP BY journey, platform`), cutoff)
	if err != nil {
		return nil, fmt.Errorf("count journey timings: %w", err)
	}
	for rows.Next() {
		var key groupKey
		state := &groupState{group: &JourneyTimingGroup{}}
		if err := rows.Scan(&key.journey, &key.platform, &state.group.Count, &state.serverCount); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan journey timing count: %w", err)
		}
		state.group.Journey, state.group.Platform = key.journey, key.platform
		state.percentilesComputed = state.group.Count >= JourneyTimingMinimumSamples
		for index, percentile := range []int{50, 75, 95} {
			state.ranks[index] = nearestRank(percentile, state.group.Count)
		}
		state.serverRank = nearestRank(75, state.serverCount)
		groups[key] = state
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close journey timing counts: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate journey timing counts: %w", err)
	}
	if len(groups) == 0 {
		return []JourneyTimingGroup{}, nil
	}

	durations, err := database.sql.QueryContext(ctx, database.bind(`SELECT journey, platform, duration_ms
		FROM performance_journey_samples WHERE recorded_at >= ? ORDER BY journey, platform, duration_ms`), cutoff)
	if err != nil {
		return nil, fmt.Errorf("read journey timing durations: %w", err)
	}
	for durations.Next() {
		var key groupKey
		var value float64
		if err := durations.Scan(&key.journey, &key.platform, &value); err != nil {
			_ = durations.Close()
			return nil, fmt.Errorf("scan journey timing duration: %w", err)
		}
		state := groups[key]
		if state == nil || !state.percentilesComputed {
			continue
		}
		state.seen++
		for index, rank := range state.ranks {
			if state.seen == rank {
				captured := value
				state.durations[index] = &captured
			}
		}
	}
	if err := durations.Close(); err != nil {
		return nil, fmt.Errorf("close journey timing durations: %w", err)
	}
	if err := durations.Err(); err != nil {
		return nil, fmt.Errorf("iterate journey timing durations: %w", err)
	}

	serverDurations, err := database.sql.QueryContext(ctx, database.bind(`SELECT journey, platform, server_ms
		FROM performance_journey_samples WHERE recorded_at >= ? AND server_ms IS NOT NULL
		ORDER BY journey, platform, server_ms`), cutoff)
	if err != nil {
		return nil, fmt.Errorf("read journey server timings: %w", err)
	}
	for serverDurations.Next() {
		var key groupKey
		var value float64
		if err := serverDurations.Scan(&key.journey, &key.platform, &value); err != nil {
			_ = serverDurations.Close()
			return nil, fmt.Errorf("scan journey server timing: %w", err)
		}
		state := groups[key]
		if state == nil || !state.percentilesComputed || state.serverCount < JourneyTimingMinimumSamples {
			continue
		}
		state.serverSeen++
		if state.serverSeen == state.serverRank {
			captured := value
			state.serverP75 = &captured
		}
	}
	if err := serverDurations.Close(); err != nil {
		return nil, fmt.Errorf("close journey server timings: %w", err)
	}
	if err := serverDurations.Err(); err != nil {
		return nil, fmt.Errorf("iterate journey server timings: %w", err)
	}

	summary := make([]JourneyTimingGroup, 0, len(groups))
	for _, state := range groups {
		group := *state.group
		if state.percentilesComputed {
			group.P50MS, group.P75MS, group.P95MS = state.durations[0], state.durations[1], state.durations[2]
			group.ServerP75MS = state.serverP75
		}
		summary = append(summary, group)
	}
	// Sort in Go: database collations differ, and the contract is byte order.
	sort.Slice(summary, func(left, right int) bool {
		if summary[left].Journey != summary[right].Journey {
			return summary[left].Journey < summary[right].Journey
		}
		return summary[left].Platform < summary[right].Platform
	})
	return summary, nil
}

// PruneJourneyTimingSamples deletes samples recorded before the cutoff.
func (database *Database) PruneJourneyTimingSamples(ctx context.Context, before time.Time) (int64, error) {
	if before.IsZero() {
		return 0, ErrInvalidJourneyTiming
	}
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM performance_journey_samples
		WHERE recorded_at < ?`), formatTime(before.UTC().Truncate(time.Minute)))
	if err != nil {
		return 0, fmt.Errorf("prune journey timings: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned journey timings: %w", err)
	}
	return deleted, nil
}

// nearestRank returns the 1-based nearest-rank index ceil(p/100 * n).
func nearestRank(percentile, count int) int {
	if count <= 0 {
		return 0
	}
	return max(1, (percentile*count+99)/100)
}

func validJourneyTimingSample(sample JourneyTimingSample) bool {
	if sample.Journey == "" || len(sample.Journey) > 32 || sample.Platform == "" || len(sample.Platform) > 16 ||
		sample.Build == "" || len(sample.Build) > 64 || !validJourneyTimingMS(sample.DurationMS) {
		return false
	}
	return sample.ServerMS == nil || validJourneyTimingMS(*sample.ServerMS)
}

func validJourneyTimingMS(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= maxJourneyTimingMS
}
