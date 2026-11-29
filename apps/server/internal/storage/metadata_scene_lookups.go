package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// queuedBackgroundScanLimit bounds how many queued background lookups one
// scene open reads. The background queue is kept a few jobs deep per worker,
// so this covers it many times over.
const queuedBackgroundScanLimit = 500

// ListQueuedBackgroundSceneLookups lists the queued background lookups of
// sceneID for scene-scoped providers that pull for linked scenes
// (LinkedSceneEnrolment), so a scene open can raise them to the interactive
// lane instead of leaving them behind the backlog.
func (database *Database) ListQueuedBackgroundSceneLookups(ctx context.Context, sceneID string) ([]Job, error) {
	if sceneID == "" {
		return nil, ErrInvalidJob
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT `+jobColumns+`
		FROM operational_jobs WHERE job_type=? AND status=? AND queue_class=?
		ORDER BY created_at, id LIMIT ?`), JobTypeMetadataProvider, JobQueued, MetadataQueueBackground,
		queuedBackgroundScanLimit)
	if err != nil {
		return nil, fmt.Errorf("list queued background scene lookups: %w", err)
	}
	var candidates []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan queued background scene lookup: %w", err)
		}
		var request struct {
			EntityID string `json:"entityId"`
		}
		if json.Unmarshal(job.RequestJSON, &request) == nil && request.EntityID == sceneID {
			candidates = append(candidates, job)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("iterate queued background scene lookups: %w", err)
	}
	result := candidates[:0]
	linked := map[string]bool{}
	for _, job := range candidates {
		var request struct {
			ProviderID string `json:"providerId"`
		}
		_ = json.Unmarshal(job.RequestJSON, &request)
		scoped, known := linked[request.ProviderID]
		if !known {
			provider, err := database.GetMetadataProvider(ctx, request.ProviderID)
			if err != nil && !errors.Is(err, ErrMetadataProviderNotFound) {
				return nil, err
			}
			scoped = err == nil && provider.Capabilities().LinkedSceneEnrolment
			linked[request.ProviderID] = scoped
		}
		if scoped {
			result = append(result, job)
		}
	}
	return result, nil
}

// PromoteQueuedMetadataJob rewrites a queued background metadata job's
// request to requestJSON, which must mark it interactive, and moves it to the
// interactive queue class. It reports false, changing nothing, when the job
// is no longer a queued background job.
func (database *Database) PromoteQueuedMetadataJob(ctx context.Context, libraryID, jobID string,
	requestJSON json.RawMessage) (Job, bool, error) {
	if libraryID == "" || jobID == "" || !json.Valid(requestJSON) {
		return Job{}, false, ErrInvalidJob
	}
	class := metadataQueueClass(JobTypeMetadataProvider, requestJSON)
	if class.String != string(MetadataQueueInteractive) {
		return Job{}, false, fmt.Errorf("%w: a promoted request must be interactive", ErrInvalidJob)
	}
	now := time.Now().UTC()
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE operational_jobs
		SET request_json=?,queue_class=?,updated_unix_nano=?,updated_at=?
		WHERE library_id=? AND id=? AND job_type=? AND status=? AND queue_class=?`),
		string(requestJSON), class, now.UnixNano(), formatTime(now), libraryID, jobID, JobTypeMetadataProvider,
		JobQueued, MetadataQueueBackground)
	if err != nil {
		return Job{}, false, fmt.Errorf("promote queued metadata job: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return Job{}, false, err
	}
	job, err := database.GetJob(ctx, libraryID, jobID)
	return job, err == nil, err
}

// ListDueSceneLookupTargets lists the scene's refresh targets that are due at
// now (overdue, or enrolled and never run) for the enabled, outbound,
// scene-scoped providers that pull for linked scenes (LinkedSceneEnrolment:
// timestamp.trade). Opening or playing the scene queues them at once rather
// than waiting for the backlog to reach them. Held providers are listed; the
// caller defers them to the hold's end.
func (database *Database) ListDueSceneLookupTargets(ctx context.Context, sceneID string,
	now time.Time) ([]MetadataProviderRefreshTarget, error) {
	if sceneID == "" || now.IsZero() {
		return nil, ErrMetadataProviderInvalid
	}
	linked, linkedArguments := metadataCapabilitySQL("p", func(capabilities MetadataProviderCapabilities) bool {
		return capabilities.LinkedSceneEnrolment
	})
	arguments := append([]any{sceneID, formatTime(now), true, true, MetadataRefreshPolicyOnInterest}, linkedArguments...)
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT t.provider_id,t.library_id,t.entity_id,
		t.next_refresh_at,p.refresh_interval_hours,t.purpose,t.paced,p.updated_at
		FROM metadata_provider_refresh_targets t JOIN metadata_providers p ON p.id=t.provider_id
		JOIN scenes s ON s.id=t.entity_id AND s.library_id=t.library_id
		WHERE t.entity_id=? AND t.next_refresh_at<=? AND p.enabled=? AND p.outbound_enabled=?
		AND (p.refresh_policy<>? OR t.purpose IN ('interest','discovery')) AND `+linked+`
		ORDER BY t.provider_id`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("list due scene lookups: %w", err)
	}
	defer rows.Close()
	var result []MetadataProviderRefreshTarget
	for rows.Next() {
		target := MetadataProviderRefreshTarget{EntityKind: "scene"}
		var due, providerUpdated string
		if err := rows.Scan(&target.ProviderID, &target.LibraryID, &target.EntityID, &due,
			&target.RefreshIntervalHours, &target.Purpose, &target.Paced, &providerUpdated); err != nil {
			return nil, fmt.Errorf("scan due scene lookup: %w", err)
		}
		if target.DueAt, err = parseTime(due); err != nil {
			return nil, err
		}
		if target.ProviderUpdatedAt, err = parseTime(providerUpdated); err != nil {
			return nil, err
		}
		result = append(result, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate due scene lookups: %w", err)
	}
	return result, nil
}
