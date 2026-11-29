package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The performer identity backfill is a maintenance operation: Core is stopped, and
// velvet-performer-identity runs a library's dry run and then its apply against the database in
// one window (docs/operations/performer-identity-backfill.md). A maintenance session holds a
// session advisory lock, so two tools never run at once, and refuses to start, or to go on between
// batches, while any other client is connected to the database: with Core stopped nothing else
// writes, so the apply repeats its dry run. Each run is an operational job of type
// performer_identity_backfill, claimed by the tool and never by Core (its workers do not launch
// the type), so its progress, result and actions read as any job's.

// PerformerIdentityMaintenanceApplication is the application_name of the tool's connections: the
// sessions the other-client check leaves out.
const PerformerIdentityMaintenanceApplication = "velvet-performer-identity"

const (
	performerIdentityMaintenanceWorker = "velvet-performer-identity"
	// performerIdentityMaintenanceLease is renewed after every batch; a resumed apply waits for an
	// interrupted one's lease to end.
	performerIdentityMaintenanceLease = 5 * time.Minute
	// performerIdentityMaintenanceBatch is the performers one batch walks between checks.
	performerIdentityMaintenanceBatch = 100
	// performerIdentityMaintenanceLock is the session advisory lock the tool holds.
	performerIdentityMaintenanceLock = "velvet-performer-identity"
)

// Performer identity backfill modes.
const (
	PerformerIdentityDryRun = "dry_run"
	PerformerIdentityApply  = "apply"
)

// PerformerIdentityBackfillRequest is a run's durable request: its mode, and for an apply the dry
// run it repeats and that dry run's fingerprint.
type PerformerIdentityBackfillRequest struct {
	Mode        string `json:"mode"`
	DryRunJobID string `json:"dryRunJobId,omitempty"`
	Inputs      string `json:"inputs,omitempty"`
}

// PerformerIdentityBackfillResult is a finished run's durable result: counts only. Merged,
// Proposed and Skipped count pairs; Repointed counts provider redirects followed.
type PerformerIdentityBackfillResult struct {
	Mode      string           `json:"mode"`
	Examined  int64            `json:"examined"`
	Merged    int64            `json:"merged"`
	Proposed  int64            `json:"proposed"`
	Repointed int64            `json:"repointed"`
	Skipped   map[string]int64 `json:"skipped"`
	// Split, SplitPeople and Ambiguous count the records holding several people's IDs: split, the
	// performers the splits created, and those left whole.
	Split       int64 `json:"split"`
	SplitPeople int64 `json:"splitPeople"`
	Ambiguous   int64 `json:"ambiguous"`
	// Actions counts the run's recorded actions, listed with the job's backfill actions.
	Actions int64 `json:"actions"`
	// Inputs fingerprints, for a dry run, what the identity check read (PerformerIdentityInputs),
	// the same when it started and when it ended.
	Inputs string `json:"inputs,omitempty"`
	// DryRunJobID is, for an apply, the dry run it repeated.
	DryRunJobID string `json:"dryRunJobId,omitempty"`
	// Seconds is how long the run took; WALBytes the write-ahead log the cluster wrote meanwhile.
	Seconds  float64 `json:"seconds"`
	WALBytes int64   `json:"walBytes"`
}

func performerIdentityResult(mode string, progress PerformerIdentityBackfillProgress) PerformerIdentityBackfillResult {
	return PerformerIdentityBackfillResult{Mode: mode, Examined: progress.Examined, Merged: progress.Merged,
		Proposed: progress.Proposed, Repointed: progress.Repointed, Skipped: progress.Skipped, Split: progress.Split,
		SplitPeople: progress.SplitPeople, Ambiguous: progress.Ambiguous, Actions: progress.Actions}
}

// sameCounts reports whether an apply counted what its dry run did.
func (result PerformerIdentityBackfillResult) sameCounts(other PerformerIdentityBackfillResult) bool {
	if result.Examined != other.Examined || result.Merged != other.Merged || result.Proposed != other.Proposed ||
		result.Repointed != other.Repointed || result.Split != other.Split || result.SplitPeople != other.SplitPeople ||
		result.Ambiguous != other.Ambiguous || result.Actions != other.Actions || len(result.Skipped) != len(other.Skipped) {
		return false
	}
	for reason, count := range result.Skipped {
		if other.Skipped[reason] != count {
			return false
		}
	}
	return true
}

// ErrPerformerIdentityMaintenanceHeld is another velvet-performer-identity holding the database.
var ErrPerformerIdentityMaintenanceHeld = errors.New("another velvet-performer-identity is running against this database")

// PerformerIdentityOtherSessionsError refuses to start, or to go on, while other clients are
// connected: Core, or anything else that could write.
type PerformerIdentityOtherSessionsError struct{ Sessions []string }

func (err *PerformerIdentityOtherSessionsError) Error() string {
	return "other clients are connected to the database (stop Core first): " + strings.Join(err.Sessions, "; ")
}

// PerformerIdentityCountsDifferError is an apply whose actions were its dry run's but whose counts
// were not.
type PerformerIdentityCountsDifferError struct {
	DryRun, Apply PerformerIdentityBackfillResult
}

func (err *PerformerIdentityCountsDifferError) Error() string {
	return fmt.Sprintf("the apply counted %+v, its dry run %+v", err.Apply, err.DryRun)
}

// PerformerIdentityMaintenanceDSN adds to dsn the session settings a maintenance run uses: its
// application_name; a lock_timeout, since nothing else should hold a lock; for the run, and not
// for the migrations an Open applies first, a statement_timeout that no one statement of the
// backfill comes near; and no idle-in-transaction or transaction timeout, which would end the
// dry run's hour-long transaction (transaction_timeout exists from PostgreSQL 17, serverVersion
// being server_version_num).
func PerformerIdentityMaintenanceDSN(dsn string, serverVersion int, migrating bool) (string, error) {
	settings := [][2]string{{"application_name", PerformerIdentityMaintenanceApplication}, {"lock_timeout", "30000"},
		{"idle_in_transaction_session_timeout", "0"}}
	if migrating {
		settings = append(settings, [2]string{"statement_timeout", "0"})
	} else {
		settings = append(settings, [2]string{"statement_timeout", "900000"})
	}
	if serverVersion >= 170000 {
		settings = append(settings, [2]string{"transaction_timeout", "0"})
	}
	dsn = strings.TrimSpace(dsn)
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			return "", fmt.Errorf("parse the database DSN: %w", err)
		}
		query := parsed.Query()
		for _, setting := range settings {
			query.Set(setting[0], setting[1])
		}
		parsed.RawQuery = query.Encode()
		return parsed.String(), nil
	}
	for _, setting := range settings {
		dsn += " " + setting[0] + "=" + setting[1]
	}
	return strings.TrimSpace(dsn), nil
}

// ServerVersionNum is the database server's server_version_num.
func (database *Database) ServerVersionNum(ctx context.Context) (int, error) {
	var version string
	if err := database.sql.QueryRowContext(ctx, `SHOW server_version_num`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read the server version: %w", err)
	}
	return strconv.Atoi(strings.TrimSpace(version))
}

// PerformerIdentityMaintenance is a maintenance session: the velvet-performer-identity tool's hold
// on the database.
type PerformerIdentityMaintenance struct {
	database *Database
	conn     *sql.Conn
}

// BeginPerformerIdentityMaintenance takes the tool's session lock and checks that no other client is
// connected.
func (database *Database) BeginPerformerIdentityMaintenance(ctx context.Context) (*PerformerIdentityMaintenance, error) {
	conn, err := database.sql.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("open the maintenance session: %w", err)
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`,
		performerIdentityMaintenanceLock).Scan(&locked); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("take the maintenance lock: %w", err)
	}
	if !locked {
		_ = conn.Close()
		return nil, ErrPerformerIdentityMaintenanceHeld
	}
	maintenance := &PerformerIdentityMaintenance{database: database, conn: conn}
	if err := maintenance.Alone(ctx); err != nil {
		_ = maintenance.Close()
		return nil, err
	}
	return maintenance, nil
}

// Close releases the session lock.
func (maintenance *PerformerIdentityMaintenance) Close() error {
	_, _ = maintenance.conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(hashtextextended($1, 0))`,
		performerIdentityMaintenanceLock)
	return maintenance.conn.Close()
}

// Alone reports, as a PerformerIdentityOtherSessionsError, the clients other than the tool connected to
// the database.
func (maintenance *PerformerIdentityMaintenance) Alone(ctx context.Context) error {
	rows, err := maintenance.conn.QueryContext(ctx, `SELECT pid, COALESCE(application_name, ''), COALESCE(usename, ''),
		COALESCE(client_addr::text, 'local'), COALESCE(state, '')
		FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()
		AND backend_type = 'client backend' AND COALESCE(application_name, '') <> $1 ORDER BY pid`,
		PerformerIdentityMaintenanceApplication)
	if err != nil {
		return fmt.Errorf("list the database's other clients: %w", err)
	}
	defer rows.Close()
	sessions := []string{}
	for rows.Next() {
		var pid int64
		var application, user, client, state string
		if err := rows.Scan(&pid, &application, &user, &client, &state); err != nil {
			return err
		}
		sessions = append(sessions, fmt.Sprintf("pid %d (%q, user %s, from %s, %s)", pid, application, user, client, state))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(sessions) > 0 {
		return &PerformerIdentityOtherSessionsError{Sessions: sessions}
	}
	return nil
}

// WALPosition is the cluster's current write-ahead log position.
func (maintenance *PerformerIdentityMaintenance) WALPosition(ctx context.Context) (string, error) {
	var position string
	if err := maintenance.conn.QueryRowContext(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&position); err != nil {
		return "", fmt.Errorf("read the WAL position: %w", err)
	}
	return position, nil
}

// WALBytesSince is the write-ahead log the cluster wrote since position.
func (maintenance *PerformerIdentityMaintenance) WALBytesSince(ctx context.Context, position string) (int64, error) {
	var written int64
	if err := maintenance.conn.QueryRowContext(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::bigint`,
		position).Scan(&written); err != nil {
		return 0, fmt.Errorf("measure the WAL written: %w", err)
	}
	return written, nil
}

// PerformerIdentityReport is told the progress after every batch.
type PerformerIdentityReport func(jobID string, progress PerformerIdentityBackfillProgress)

// DryRun runs a library's dry run as a job of its own, in one transaction, and returns its result.
// The library's fingerprint must be the same when it ends as when it began.
func (maintenance *PerformerIdentityMaintenance) DryRun(ctx context.Context, libraryID string,
	report PerformerIdentityReport) (Job, PerformerIdentityBackfillResult, error) {
	database := maintenance.database
	if err := maintenance.Alone(ctx); err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	job, err := maintenance.startJob(ctx, libraryID, PerformerIdentityBackfillRequest{Mode: PerformerIdentityDryRun}, 1)
	if err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	started := time.Now()
	position, err := maintenance.WALPosition(ctx)
	if err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	inputs, err := database.PerformerIdentityInputs(ctx, libraryID)
	if err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	progress, err := database.PerformerIdentityBackfillDryRun(ctx, job.ID, libraryID, performerIdentityMaintenanceBatch,
		func(progress PerformerIdentityBackfillProgress) error {
			return maintenance.between(ctx, job, progress, report)
		})
	if err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	finished, err := database.PerformerIdentityInputs(ctx, libraryID)
	if err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	if finished != inputs {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job,
			&PerformerIdentityInputsChangedError{Changed: ChangedPerformerIdentityInputs(inputs, finished)})
	}
	result := performerIdentityResult(PerformerIdentityDryRun, progress)
	result.Inputs, result.Seconds = inputs, time.Since(started).Seconds()
	if result.WALBytes, err = maintenance.WALBytesSince(ctx, position); err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	return maintenance.succeed(ctx, job, result)
}

// Apply runs the apply of a library's succeeded dry run as a job of its own, stopping at the first
// action that is not the dry run's.
func (maintenance *PerformerIdentityMaintenance) Apply(ctx context.Context, libraryID, dryRunJobID string,
	report PerformerIdentityReport) (Job, PerformerIdentityBackfillResult, error) {
	dryRun, err := maintenance.database.GetJob(ctx, libraryID, dryRunJobID)
	if err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	var request PerformerIdentityBackfillRequest
	var result PerformerIdentityBackfillResult
	if dryRun.Type != JobTypePerformerIdentityBackfill || dryRun.Status != JobSucceeded ||
		json.Unmarshal(dryRun.RequestJSON, &request) != nil || request.Mode != PerformerIdentityDryRun ||
		json.Unmarshal(dryRun.ResultJSON, &result) != nil || result.Inputs == "" {
		return Job{}, PerformerIdentityBackfillResult{}, fmt.Errorf("%s is not a succeeded performer identity dry run of this library", dryRunJobID)
	}
	if err := maintenance.Alone(ctx); err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	job, err := maintenance.startJob(ctx, libraryID, PerformerIdentityBackfillRequest{Mode: PerformerIdentityApply,
		DryRunJobID: dryRunJobID, Inputs: result.Inputs}, 20)
	if err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	return maintenance.apply(ctx, job, report)
}

// ResumeApply goes on with an interrupted apply after its last committed performer, once the
// interrupted run's lease has ended.
func (maintenance *PerformerIdentityMaintenance) ResumeApply(ctx context.Context, libraryID, jobID string,
	report PerformerIdentityReport) (Job, PerformerIdentityBackfillResult, error) {
	if err := maintenance.Alone(ctx); err != nil {
		return Job{}, PerformerIdentityBackfillResult{}, err
	}
	for {
		job, err := maintenance.database.GetJob(ctx, libraryID, jobID)
		if err != nil {
			return Job{}, PerformerIdentityBackfillResult{}, err
		}
		var request PerformerIdentityBackfillRequest
		if job.Type != JobTypePerformerIdentityBackfill || json.Unmarshal(job.RequestJSON, &request) != nil ||
			request.Mode != PerformerIdentityApply {
			return Job{}, PerformerIdentityBackfillResult{}, fmt.Errorf("%s is not a performer identity apply of this library", jobID)
		}
		if job.Status != JobQueued && job.Status != JobRunning {
			return job, PerformerIdentityBackfillResult{}, fmt.Errorf("the apply %s is %s, not interrupted", jobID, job.Status)
		}
		claimed, err := maintenance.database.ClaimJob(ctx, job.ID, performerIdentityMaintenanceWorker, performerIdentityMaintenanceLease)
		if err == nil {
			// A resume does not read the library's fingerprint again: it changed with the apply's
			// own commits. Core must stay stopped from the dry run to the end of the apply; one that
			// ran meanwhile is caught here, cheaply.
			if err := maintenance.database.performerIdentityCoreRan(ctx, job, libraryID); err != nil {
				return claimed, PerformerIdentityBackfillResult{}, maintenance.fail(claimed, err)
			}
			return maintenance.apply(ctx, claimed, report)
		}
		if !errors.Is(err, ErrJobConflict) || job.LeaseExpiresAt == nil {
			return job, PerformerIdentityBackfillResult{}, err
		}
		// The interrupted run's lease has not ended yet.
		select {
		case <-ctx.Done():
			return job, PerformerIdentityBackfillResult{}, ctx.Err()
		case <-time.After(min(time.Until(*job.LeaseExpiresAt)+time.Second, 30*time.Second)):
		}
	}
}

// PerformerIdentityCoreRanError refuses to resume an apply after Core ran while it was
// interrupted: what Core did is not in the dry run the apply repeats. Run a new dry run.
type PerformerIdentityCoreRanError struct{ Signs []string }

func (err *PerformerIdentityCoreRanError) Error() string {
	return "Core ran while the apply was interrupted (" + strings.Join(err.Signs, "; ") + "); run a new dry run instead of resuming"
}

// performerIdentityCoreRan reports, as a PerformerIdentityCoreRanError, signs that something other
// than the tool wrote since an interrupted apply's last checkpoint: its job queued again (only
// Core's recovery does that), or identity inputs of the library written after the checkpoint (scene
// links carry no time; a provider apply that links one writes claims too). The tool's own writes all
// commit with a checkpoint, and an interrupted performer's rolled back.
func (database *Database) performerIdentityCoreRan(ctx context.Context, job Job, libraryID string) error {
	signs := []string{}
	if job.Status == JobQueued {
		signs = append(signs, "its job was queued again, as Core's recovery does")
	}
	var checkpoint string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT updated_at FROM performer_identity_backfill_checkpoints
		WHERE job_id = ?`), job.ID).Scan(&checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // nothing committed yet: the apply's first transaction checks the fingerprint
	}
	if err != nil {
		return fmt.Errorf("read the apply's checkpoint: %w", err)
	}
	stamp := func(column string) string { return `NULLIF(` + column + `, '')::timestamptz > $2::timestamptz` }
	for _, input := range []struct{ name, query string }{
		{"performers", `SELECT 1 FROM catalog_entities WHERE library_id = $1 AND kind = 'performer' AND (` +
			stamp("updated_at") + ` OR ` + stamp("created_at") + `)`},
		{"provider IDs", `SELECT 1 FROM catalog_entity_aliases alias JOIN catalog_entities entity ON entity.id = alias.entity_id
			WHERE entity.library_id = $1 AND entity.kind = 'performer' AND ` + stamp("alias.created_at")},
		{"claims", `SELECT 1 FROM relational_metadata_claims claim JOIN catalog_entities entity ON entity.id = claim.entity_id
			WHERE entity.library_id = $1 AND entity.kind = 'performer' AND (` + stamp("claim.created_at") + ` OR ` + stamp("claim.observed_at") + `)`},
		{"merges", `SELECT 1 FROM catalog_entity_merge_events WHERE library_id = $1 AND kind = 'performer' AND (` +
			stamp("occurred_at") + ` OR ` + stamp("reversed_at") + `)`},
		{"decisions", `SELECT 1 FROM metadata_provider_match_candidates WHERE library_id = $1 AND entity_kind = 'performer' AND (` +
			stamp("updated_at") + ` OR ` + stamp("reviewed_at") + `)`},
	} {
		var found int
		err := database.sql.QueryRowContext(ctx, input.query+` LIMIT 1`, libraryID, checkpoint).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("look for %s written since the checkpoint: %w", input.name, err)
		}
		signs = append(signs, input.name+" written after its last checkpoint")
	}
	if len(signs) > 0 {
		return &PerformerIdentityCoreRanError{Signs: signs}
	}
	return nil
}

// apply walks a claimed apply to its end. A run that stops for another client, an interruption or a
// lost connection stays claimable, and ResumeApply goes on with it; one that leaves its dry run, or
// whose library changed, fails.
func (maintenance *PerformerIdentityMaintenance) apply(ctx context.Context, job Job,
	report PerformerIdentityReport) (Job, PerformerIdentityBackfillResult, error) {
	database := maintenance.database
	var request PerformerIdentityBackfillRequest
	if err := json.Unmarshal(job.RequestJSON, &request); err != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
	}
	var dryRun PerformerIdentityBackfillResult
	dryJob, err := database.GetJob(ctx, job.LibraryID, request.DryRunJobID)
	if err != nil || json.Unmarshal(dryJob.ResultJSON, &dryRun) != nil {
		return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, fmt.Errorf("read the dry run %s: %v", request.DryRunJobID, err))
	}
	started := time.Now()
	position, err := maintenance.WALPosition(ctx)
	if err != nil {
		return job, PerformerIdentityBackfillResult{}, err
	}
	progress := PerformerIdentityBackfillProgress{}
	for !progress.Done {
		if err := maintenance.Alone(ctx); err != nil {
			return job, PerformerIdentityBackfillResult{}, err
		}
		progress, err = database.ApplyPerformerIdentityBackfill(ctx, PerformerIdentityApplyParams{JobID: job.ID,
			LibraryID: job.LibraryID, Limit: performerIdentityMaintenanceBatch, DryRunJobID: request.DryRunJobID,
			Inputs: request.Inputs})
		var diverged *PerformerIdentityApplyDivergedError
		var changed *PerformerIdentityInputsChangedError
		if errors.As(err, &diverged) || errors.As(err, &changed) {
			return job, PerformerIdentityBackfillResult{}, maintenance.fail(job, err)
		}
		if err != nil {
			return job, PerformerIdentityBackfillResult{}, err
		}
		if err := maintenance.between(ctx, job, progress, report); err != nil {
			return job, PerformerIdentityBackfillResult{}, err
		}
	}
	result := performerIdentityResult(PerformerIdentityApply, progress)
	result.DryRunJobID, result.Seconds = request.DryRunJobID, time.Since(started).Seconds()
	if result.WALBytes, err = maintenance.WALBytesSince(ctx, position); err != nil {
		return job, PerformerIdentityBackfillResult{}, err
	}
	if !result.sameCounts(dryRun) {
		return job, result, maintenance.fail(job, &PerformerIdentityCountsDifferError{DryRun: dryRun, Apply: result})
	}
	return maintenance.succeed(ctx, job, result)
}

// startJob creates and claims a run's job.
func (maintenance *PerformerIdentityMaintenance) startJob(ctx context.Context, libraryID string,
	request PerformerIdentityBackfillRequest, attempts int64) (Job, error) {
	database := maintenance.database
	total, err := database.CountLibraryPerformers(ctx, libraryID)
	if err != nil {
		return Job{}, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return Job{}, err
	}
	job, _, err := database.CreateJob(ctx, CreateJobParams{LibraryID: libraryID, Type: JobTypePerformerIdentityBackfill,
		IdempotencyKey: "performer_identity_backfill:" + request.Mode + ":" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10),
		MaxAttempts:    attempts, ProgressTotal: total, ProgressUnit: "performers", RequestJSON: encoded})
	if err != nil {
		return Job{}, err
	}
	return database.ClaimJob(ctx, job.ID, performerIdentityMaintenanceWorker, performerIdentityMaintenanceLease)
}

// between checks, after a batch, that the tool is still alone, renews the job's lease and reports.
func (maintenance *PerformerIdentityMaintenance) between(ctx context.Context, job Job, progress PerformerIdentityBackfillProgress,
	report PerformerIdentityReport) error {
	if err := maintenance.Alone(ctx); err != nil {
		return err
	}
	if _, err := maintenance.database.UpdateJobProgress(ctx, job.ID, UpdateJobProgressParams{WorkerID: performerIdentityMaintenanceWorker,
		Progress: JobProgress{Current: progress.Examined, Total: max(job.Progress.Total, progress.Examined), Unit: "performers"}},
		performerIdentityMaintenanceLease); err != nil {
		return err
	}
	if report != nil {
		report(job.ID, progress)
	}
	return nil
}

func (maintenance *PerformerIdentityMaintenance) succeed(ctx context.Context, job Job,
	result PerformerIdentityBackfillResult) (Job, PerformerIdentityBackfillResult, error) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return job, result, err
	}
	finished, err := maintenance.database.FinishJob(ctx, job.ID, FinishJobParams{WorkerID: performerIdentityMaintenanceWorker,
		Status: JobSucceeded, Result: encoded})
	if err != nil {
		return job, result, err
	}
	return finished, result, nil
}

// fail ends a run's job as failed with err, and returns err.
func (maintenance *PerformerIdentityMaintenance) fail(job Job, err error) error {
	code := "performer_identity_backfill_failed"
	var diverged *PerformerIdentityApplyDivergedError
	var changed *PerformerIdentityInputsChangedError
	var counts *PerformerIdentityCountsDifferError
	switch {
	case errors.As(err, &diverged):
		code = "performer_identity_apply_diverged"
	case errors.As(err, &changed):
		code = "performer_identity_inputs_changed"
	case errors.As(err, &counts):
		code = "performer_identity_counts_differ"
	case errors.As(err, new(*PerformerIdentityCoreRanError)):
		code = "performer_identity_core_ran"
	}
	message := err.Error()
	if len(message) > 900 {
		message = message[:900]
	}
	// The job ends even when the run's context was cancelled.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = maintenance.database.FinishJob(ctx, job.ID, FinishJobParams{WorkerID: performerIdentityMaintenanceWorker,
		Status: JobFailed, Error: JobError{Code: code, Message: message}})
	return err
}
