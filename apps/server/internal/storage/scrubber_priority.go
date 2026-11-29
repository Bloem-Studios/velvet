package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Scrubber priority. A scene card shows its swipe preview once
// the scene's scrubber is ready: the sprite (the strip of timeline frames) and
// the seek manifest written from it. The background walk queues a sprite for
// every rendition, oldest first, so a library's backlog takes weeks to drain.
// When a viewer's cards show scenes whose scrubber is still pending, Web asks
// for those scenes to go first. Their pending hover previews are marked too,
// and the preview generation policy never holds a marked job.
//
// A priority is a mark on work that is already queued: the pending sprite or
// seek manifest's queued job. Marking never creates a job, retries a failed
// or stale asset, or wakes a job whose claim is backed off. A job whose file
// is kept off the GPU (gpu_file_quarantine) is marked like any other, since a
// mark is the only way a held preview or scrubber runs on demand; it still
// runs in software (the policy forces it, and no GPU is offered that file).
// Marking does not change a job's lane, so the lane's worker count,
// processing permits, resource admission and the per-device breakers bound
// the work as before: only the order the lane starts its queued jobs in
// changes (see jobs.viewPriorityShare for the backlog's fair share).
//
// A mark holds no account, subject or session: only the job and when it was
// last asked for. Who looked at what is user data, which Core never keeps.
const (
	// ScrubberPriorityScenesPerRequest bounds the scenes one request names.
	ScrubberPriorityScenesPerRequest = 48
	// scrubberPriorityKept bounds the marks kept; past it, the oldest go.
	scrubberPriorityKept = 1000
	// scrubberPriorityExpiry is how long a mark counts after its last ask.
	scrubberPriorityExpiry = 24 * time.Hour
)

// ErrScrubberPriorityInvalid rejects a request without scenes or with too many.
var ErrScrubberPriorityInvalid = errors.New("invalid scrubber priority request")

const scrubberPriorityTableSQL = `CREATE TABLE IF NOT EXISTS generated_asset_view_priorities (
	job_id VARCHAR(36) PRIMARY KEY REFERENCES operational_jobs(id) ON DELETE CASCADE,
	requested_unix_nano BIGINT NOT NULL
)`

const scrubberPriorityOrderIndexSQL = `CREATE INDEX IF NOT EXISTS generated_asset_view_priorities_order_idx
	ON generated_asset_view_priorities (requested_unix_nano DESC, job_id)`

// PrioritizeSceneScrubbers marks the queued jobs of the pending sprites, seek
// manifests and hover previews (preview, preview_stereo) of
// sceneIDs in libraryID to run ahead of their lane's backlog, and reports how
// many it marked. A marked job is on-demand work: the preview generation
// policy never holds it (see PreviewGenerationPolicy). Scenes of another library, and
// scenes with no such queued job, mark nothing. A job marked again moves to
// the front of the marked jobs.
func (database *Database) PrioritizeSceneScrubbers(ctx context.Context, libraryID string, sceneIDs []string,
	now time.Time) (int, error) {
	unique := make([]string, 0, len(sceneIDs))
	seen := make(map[string]struct{}, len(sceneIDs))
	for _, id := range sceneIDs {
		if _, duplicate := seen[id]; duplicate || id == "" {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if libraryID == "" || len(unique) == 0 || len(unique) > ScrubberPriorityScenesPerRequest {
		return 0, ErrScrubberPriorityInvalid
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin scrubber priority: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	arguments := []any{now.UnixNano(), libraryID}
	for _, id := range unique {
		arguments = append(arguments, id)
	}
	arguments = append(arguments, JobTypeGeneratedAsset, JobQueued, now.UnixNano(),
		likeFragment(interactiveRequestFragment), likeFragment(previewRefreshRequestFragment))
	result, err := transaction.ExecContext(ctx, database.bind(`INSERT INTO generated_asset_view_priorities
		(job_id,requested_unix_nano)
		SELECT DISTINCT asset.job_id,CAST(? AS BIGINT) FROM scenes scene
		JOIN editions edition ON edition.scene_id=scene.id
		JOIN presentations presentation ON presentation.edition_id=edition.id
		JOIN renditions rendition ON rendition.presentation_id=presentation.id
		JOIN generated_asset_renditions link ON link.rendition_id=rendition.id
		JOIN generated_assets asset ON asset.id=link.asset_id AND asset.blob_id=rendition.blob_id
			AND asset.library_id=scene.library_id
		JOIN operational_jobs job ON job.id=asset.job_id
		WHERE scene.library_id=? AND scene.id IN (`+placeholders(len(unique))+`)
		AND asset.asset_type IN ('sprite','vtt','preview','preview_stereo') AND asset.status='pending'
		AND job.job_type=? AND job.status=? AND job.claim_not_before_unix_nano<=?
		AND job.request_json NOT LIKE ? AND job.request_json NOT LIKE ?
		AND NOT EXISTS (SELECT 1 FROM generated_assets newer
			JOIN generated_asset_renditions newer_link ON newer_link.asset_id=newer.id
			WHERE newer.library_id=asset.library_id AND newer_link.rendition_id=rendition.id
			AND newer.asset_type=asset.asset_type AND (newer.created_at,newer.id)>(asset.created_at,asset.id))
		ON CONFLICT (job_id) DO UPDATE SET requested_unix_nano=excluded.requested_unix_nano`), arguments...)
	if err != nil {
		return 0, fmt.Errorf("mark scrubber priority: %w", err)
	}
	marked, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count scrubber priority: %w", err)
	}
	if err := pruneScrubberPriorities(ctx, database, transaction, now); err != nil {
		return 0, err
	}
	if err := transaction.Commit(); err != nil {
		return 0, fmt.Errorf("commit scrubber priority: %w", err)
	}
	return int(marked), nil
}

// pruneScrubberPriorities drops expired marks, marks of jobs that finished
// long enough ago that no follow-up will carry them, and the oldest marks
// past scrubberPriorityKept.
func pruneScrubberPriorities(ctx context.Context, database *Database, transaction *sql.Tx, now time.Time) error {
	for _, step := range []struct {
		what      string
		statement string
		arguments []any
	}{
		{"expire", `DELETE FROM generated_asset_view_priorities WHERE requested_unix_nano<?`,
			[]any{now.Add(-scrubberPriorityExpiry).UnixNano()}},
		// A finished sprite's mark moves to its seek manifest as it finishes
		// (CarryScrubberPriority); a minute later nothing will carry it.
		{"drop finished", `DELETE FROM generated_asset_view_priorities WHERE requested_unix_nano<?
			AND NOT EXISTS (SELECT 1 FROM operational_jobs job WHERE job.id=generated_asset_view_priorities.job_id
				AND job.status IN ('queued','running'))`, []any{now.Add(-time.Minute).UnixNano()}},
		{"bound", `DELETE FROM generated_asset_view_priorities WHERE job_id IN (
			SELECT job_id FROM generated_asset_view_priorities
			ORDER BY requested_unix_nano DESC,job_id OFFSET ?)`, []any{scrubberPriorityKept}},
	} {
		if _, err := transaction.ExecContext(ctx, database.bind(step.statement), step.arguments...); err != nil {
			return fmt.Errorf("%s scrubber priorities: %w", step.what, err)
		}
	}
	return nil
}

// CarryScrubberPriority moves the mark of a finished sprite's job to the job
// of the seek manifest written from it, so a marked scene's scrubber is not
// left behind the background lane's backlog for its last step. A sprite job
// that holds no mark carries nothing.
func (database *Database) CarryScrubberPriority(ctx context.Context, fromJobID, toJobID string) error {
	if fromJobID == "" || toJobID == "" || fromJobID == toJobID {
		return nil
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin scrubber priority carry: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	if _, err := transaction.ExecContext(ctx, database.bind(`INSERT INTO generated_asset_view_priorities
		(job_id,requested_unix_nano)
		SELECT job.id,priority.requested_unix_nano FROM generated_asset_view_priorities priority
		JOIN operational_jobs job ON job.id=? AND job.job_type=? AND job.status=?
		WHERE priority.job_id=?
		ON CONFLICT (job_id) DO UPDATE SET requested_unix_nano=GREATEST(
			generated_asset_view_priorities.requested_unix_nano,excluded.requested_unix_nano)`),
		toJobID, JobTypeGeneratedAsset, JobQueued, fromJobID); err != nil {
		return fmt.Errorf("carry scrubber priority: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, database.bind(
		`DELETE FROM generated_asset_view_priorities WHERE job_id=?`), fromJobID); err != nil {
		return fmt.Errorf("release carried scrubber priority: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit scrubber priority carry: %w", err)
	}
	return nil
}

// ListViewPriorityGeneratedAssetJobs lists the runnable jobs of lane that
// hold a scrubber priority mark, most recently asked for first. Only the
// sprite, stereo preview and background lanes hold marked work; any other
// lane lists none.
// The jobs are the ones ListRunnableGeneratedAssetJobs would list for the
// lane (the same predicate, the same claim backoff), so a mark only reorders.
func (database *Database) ListViewPriorityGeneratedAssetJobs(ctx context.Context, lane GeneratedAssetJobLane,
	limit int, skipHeavy bool) ([]Job, error) {
	if limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: view priority job parameters are invalid", ErrInvalidJob)
	}
	if lane != GeneratedAssetJobLaneSprite && lane != GeneratedAssetJobLaneBackground &&
		lane != GeneratedAssetJobLaneStereoPreview {
		return []Job{}, nil
	}
	predicate, laneArguments, err := generatedAssetLanePredicate(lane, skipHeavy)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	arguments := append([]any{now.Add(-scrubberPriorityExpiry).UnixNano(), JobTypeGeneratedAsset, JobQueued},
		laneArguments...)
	return database.listRunnableGeneratedAssetJobQuery(ctx, `SELECT `+qualifiedJobColumns+`
		FROM generated_asset_view_priorities priority
		JOIN operational_jobs jobs ON jobs.id=priority.job_id
		JOIN generated_assets assets ON assets.job_id=jobs.id
		WHERE priority.requested_unix_nano>=? AND jobs.job_type=? AND jobs.status=? AND `+predicate+`
		AND jobs.claim_not_before_unix_nano<=?
		ORDER BY priority.requested_unix_nano DESC,priority.job_id LIMIT ?`,
		append(arguments, now.UnixNano(), limit))
}
