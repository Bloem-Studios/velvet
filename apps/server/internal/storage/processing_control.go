package storage

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var ErrProcessingPolicyInvalid = errors.New("invalid processing policy")

// ProcessingPolicy controls admission, never cancellation or interactive playback.
// Paused stops GPU/CPU background work (hashing, fingerprinting, generation,
// backfill). MetadataLookupsPaused stops background metadata provider lookups,
// which are network work and are not held by Paused or the mode's budget.
type ProcessingPolicy struct {
	Paused                bool             `json:"paused"`
	Mode                  string           `json:"mode"`
	MetadataLookupsPaused bool             `json:"metadataLookupsPaused,omitempty"`
	PreviewSampling       *PreviewSampling `json:"previewSampling,omitempty"`
	BackgroundCPUPercent  int              `json:"backgroundCPUPercent,omitempty"`
	// PreviewGeneration is the background policy for hover previews and
	// scrubbers. Nil reads as DefaultPreviewGeneration, for a
	// new installation and for one that stored its policy before it existed.
	PreviewGeneration *PreviewGenerationPolicy `json:"previewGeneration,omitempty"`
}

const DefaultBackgroundCPUPercent = 50

func ValidBackgroundCPUPercent(percent int) bool { return percent >= 10 && percent <= 100 }

func (policy ProcessingPolicy) CPUPercent() int {
	if policy.BackgroundCPUPercent == 0 {
		return DefaultBackgroundCPUPercent
	}
	return policy.BackgroundCPUPercent
}

type ProcessingSummary struct {
	ProcessingPolicy
	Queued  int64
	Running int64
	// Failed counts the jobs that failed in the past 24 hours, except
	// metadata lookups ended by a provider's rate limit with a retry
	// scheduled for when the hold ends: those are RateLimited.
	Failed      int64
	RateLimited int64
	// FailedReasons groups Failed by error code, most first, at most
	// processingFailureReasonLimit of them.
	FailedReasons []ProcessingFailureReason
	ActiveJobs    []Job
}

// ProcessingFailureReason is how many jobs in ProcessingSummary.Failed
// failed with one error code; Code is "unknown" for a failure without one.
type ProcessingFailureReason struct {
	Code  string
	Count int64
}

// ProcessingFailureRateLimited is the error code of a metadata lookup ended
// by a provider's rate limit.
const ProcessingFailureRateLimited = "rate_limited"

const processingFailureReasonLimit = 20

func (database *Database) GetProcessingPolicy(ctx context.Context) (ProcessingPolicy, error) {
	return readProcessingPolicy(ctx, database.sql)
}

func readProcessingPolicy(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (ProcessingPolicy, error) {
	policy := ProcessingPolicy{Mode: "standard"}
	var raw string
	err := queryer.QueryRowContext(ctx, `SELECT value FROM server_settings WHERE key=$1`, processingPolicySetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	if json.Unmarshal([]byte(raw), &policy) != nil || !policy.valid() {
		return ProcessingPolicy{}, ErrProcessingPolicyInvalid
	}
	return policy, nil
}
func (policy ProcessingPolicy) valid() bool {
	return (policy.Mode == "low" || policy.Mode == "standard" || policy.Mode == "high") &&
		(policy.PreviewSampling == nil || policy.PreviewSampling.Valid()) &&
		ValidBackgroundCPUPercent(policy.CPUPercent()) &&
		(policy.PreviewGeneration == nil || policy.PreviewGeneration.Valid())
}
func (database *Database) SetProcessingPolicy(ctx context.Context, policy ProcessingPolicy) error {
	if !policy.valid() {
		return ErrProcessingPolicyInvalid
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at) VALUES (?,?,?)
 ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`), "background-processing.v1", string(raw), formatTime(time.Now()))
	return err
}

// processingPolicySetting is the server setting holding ProcessingPolicy.
const processingPolicySetting = "background-processing.v1"

// processingPolicyCompareAttempts bounds how often an update retries after a
// concurrent write changed the document under it.
const processingPolicyCompareAttempts = 16

// ErrProcessingPolicyConflict means concurrent writers kept changing the
// policy until an update gave up.
var ErrProcessingPolicyConflict = errors.New("processing policy changed concurrently")

// processingPolicyBeforeWrite runs between an update's read and its write;
// tests use it to interleave a concurrent writer.
var processingPolicyBeforeWrite func()

// UpdateProcessingPolicy applies change to the stored policy with a
// compare-and-set on the document: the write lands only if the document is
// still what was read, else it reads again and re-applies change. Fields
// change leaves alone are never reverted by a concurrent writer's update.
func (database *Database) UpdateProcessingPolicy(ctx context.Context,
	change func(ProcessingPolicy) ProcessingPolicy) (ProcessingPolicy, error) {
	for range processingPolicyCompareAttempts {
		raw, found, err := database.ServerSetting(ctx, processingPolicySetting)
		if err != nil {
			return ProcessingPolicy{}, err
		}
		current := ProcessingPolicy{Mode: "standard"}
		if found {
			// A document that does not read as a policy is replaced.
			if json.Unmarshal([]byte(raw), &current) != nil || !current.valid() {
				current = ProcessingPolicy{Mode: "standard"}
			}
		}
		next := change(current)
		if !next.valid() {
			return ProcessingPolicy{}, ErrProcessingPolicyInvalid
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return ProcessingPolicy{}, err
		}
		if hook := processingPolicyBeforeWrite; hook != nil {
			hook()
		}
		now := formatTime(time.Now())
		var result sql.Result
		if found {
			result, err = database.sql.ExecContext(ctx, database.bind(`UPDATE server_settings SET value=?,updated_at=?
				WHERE key=? AND value=?`), string(encoded), now, processingPolicySetting, raw)
		} else {
			result, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
				VALUES (?,?,?) ON CONFLICT (key) DO NOTHING`), processingPolicySetting, string(encoded), now)
		}
		if err != nil {
			return ProcessingPolicy{}, fmt.Errorf("update processing policy: %w", err)
		}
		if changed, err := result.RowsAffected(); err != nil {
			return ProcessingPolicy{}, fmt.Errorf("read processing policy update: %w", err)
		} else if changed == 1 {
			return next, nil
		}
	}
	return ProcessingPolicy{}, ErrProcessingPolicyConflict
}

func (database *Database) GetProcessingSummary(ctx context.Context) (ProcessingSummary, error) {
	policy, err := database.GetProcessingPolicy(ctx)
	if err != nil {
		return ProcessingSummary{}, err
	}
	result := ProcessingSummary{ProcessingPolicy: policy, FailedReasons: []ProcessingFailureReason{}, ActiveJobs: []Job{}}
	if err = database.countProcessingJobs(ctx, &result, time.Now().Add(-24*time.Hour)); err != nil {
		return result, err
	}
	rows, err := database.sql.QueryContext(ctx, `SELECT `+jobColumns+` FROM operational_jobs WHERE status IN ('running','cancelling') ORDER BY updated_unix_nano DESC,id DESC LIMIT 6`)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		job, scanErr := scanJob(rows)
		if scanErr != nil {
			rows.Close()
			return result, scanErr
		}
		result.ActiveJobs = append(result.ActiveJobs, job)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	if err = database.loadJobSubtasksForJobs(ctx, result.ActiveJobs); err != nil {
		return result, err
	}
	err = database.loadJobAssetTypes(ctx, result.ActiveJobs)
	return result, err
}

// countProcessingJobs counts queued and running jobs, and the jobs that
// failed since then by error code, in one pass.
func (database *Database) countProcessingJobs(ctx context.Context, result *ProcessingSummary, since time.Time) error {
	// One statement, so one snapshot, with each part on its own index-only
	// scan: queued and running jobs on operational_jobs_processing_summary_idx
	// (whose repeated keys deduplicate however many jobs are queued), and
	// only the past day's failures, with their reason and retry, on
	// operational_jobs_recent_failures_idx. Each status is named as the
	// partial indexes name it, so the planner can use them.
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT 'queued', '', FALSE, COUNT(*)
 FROM operational_jobs WHERE status='queued'
 UNION ALL SELECT 'running', '', FALSE, COUNT(*)
 FROM operational_jobs WHERE status IN ('running','cancelling')
 UNION ALL SELECT 'failed', COALESCE(error_code,''), retry_scheduled, COUNT(*)
 FROM operational_jobs WHERE status='failed' AND completed_at >= ?
 GROUP BY COALESCE(error_code,''), retry_scheduled`), formatTime(since))
	if err != nil {
		return fmt.Errorf("count processing jobs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var group, code string
		var retryScheduled bool
		var count int64
		if err := rows.Scan(&group, &code, &retryScheduled, &count); err != nil {
			return fmt.Errorf("count processing jobs: %w", err)
		}
		switch {
		case group == "queued":
			result.Queued += count
		case group == "running":
			result.Running += count
		case code == ProcessingFailureRateLimited && retryScheduled:
			result.RateLimited += count
		default:
			// A rate-limited lookup with no retry scheduled (an on-demand
			// refresh) is a failure the person has to act on.
			if code == "" {
				code = "unknown"
			}
			result.Failed += count
			result.FailedReasons = appendFailureReason(result.FailedReasons, code, count)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count processing jobs: %w", err)
	}
	slices.SortFunc(result.FailedReasons, func(a, b ProcessingFailureReason) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return strings.Compare(a.Code, b.Code)
	})
	if len(result.FailedReasons) > processingFailureReasonLimit {
		result.FailedReasons = result.FailedReasons[:processingFailureReasonLimit]
	}
	return nil
}

// appendFailureReason adds count to code's reason, so a code split across
// rows (a scheduled retry flag on some of them) is one reason.
func appendFailureReason(reasons []ProcessingFailureReason, code string, count int64) []ProcessingFailureReason {
	for index := range reasons {
		if reasons[index].Code == code {
			reasons[index].Count += count
			return reasons
		}
	}
	return append(reasons, ProcessingFailureReason{Code: code, Count: count})
}
