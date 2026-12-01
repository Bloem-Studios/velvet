package storage

import "context"

// Bloem: the background lane offers provider artwork first, cheaply.
//
// Upstream lists the background generated-asset lane as bound provider portraits, then other
// thumbnails, then the rest. It found the portraits by materializing every pending one and fetching
// their jobs 500 at a time, on every scheduling pass: written for "a handful of portraits", it read
// 134k on CT192 (2026-12-01), so a pass took about a minute and launched a few jobs, and the 29k
// scene covers from StashDB/ThePornDB (listed after every portrait) never started. These read the
// same jobs with the lane's ordinary oldest-first query and LIMIT, which stops at the first matches.
// Provider scene covers come first (every scene grid shows them), then bound portraits as upstream.

const (
	bloemProviderSceneCoverPattern = `%"recipeVersion":"provider-scene-cover-v1"%`
	bloemProviderPortraitPattern   = `%"recipeVersion":"provider-portrait-v1"%`
)

// bloemProviderArtworkFirst lists, oldest first, up to limit queued background jobs of provider scene
// covers, then of provider portraits bound to a performer. lanePredicate and arguments are the
// background lane's (including the job type and queued status the list query starts with).
func (database *Database) bloemProviderArtworkFirst(ctx context.Context, lanePredicate string, arguments []any,
	limit int) ([]Job, error) {
	covers, err := database.listRunnableGeneratedAssetJobs(ctx,
		lanePredicate+` AND assets.asset_type = ? AND assets.parameters_json LIKE ?`,
		append(append([]any{}, arguments...), generatedAssetThumbnailType, bloemProviderSceneCoverPattern), limit)
	if err != nil || len(covers) == limit {
		return covers, err
	}
	portraits, err := database.listRunnableGeneratedAssetJobs(ctx,
		lanePredicate+` AND assets.asset_type = ? AND assets.parameters_json LIKE ?
		AND EXISTS (SELECT 1 FROM catalog_artwork_bindings b WHERE b.asset_id=assets.id
			AND b.target_kind='performer' AND b.role='portrait')`,
		append(append([]any{}, arguments...), generatedAssetThumbnailType, bloemProviderPortraitPattern),
		limit-len(covers))
	if err != nil {
		return nil, err
	}
	return bloemAppendNewJobs(covers, portraits), nil
}

// bloemAppendNewJobs appends the jobs of more that first does not already hold, keeping order.
func bloemAppendNewJobs(first, more []Job) []Job {
	seen := make(map[string]bool, len(first))
	for _, job := range first {
		seen[job.ID] = true
	}
	result := append([]Job{}, first...)
	for _, job := range more {
		if !seen[job.ID] {
			seen[job.ID] = true
			result = append(result, job)
		}
	}
	return result
}

// ListBloemProviderArtworkJobs lists up to limit queued background jobs of provider artwork for the
// jobs service's provider artwork lane: provider scene covers, then provider portraits bound to a
// performer, then any other provider thumbnail (studio logos and marks, unbound portraits), each
// oldest first. A job whose claim was deferred is not listed until its backoff passes.
func (database *Database) ListBloemProviderArtworkJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit < 1 || limit > 500 {
		return nil, ErrInvalidJob
	}
	predicate := `assets.asset_type = ? AND jobs.request_json NOT LIKE ?`
	arguments := []any{JobTypeGeneratedAsset, JobQueued, generatedAssetThumbnailType, likeFragment(interactiveRequestFragment)}
	first, err := database.bloemProviderArtworkFirst(ctx, predicate, arguments, limit)
	if err != nil || len(first) == limit {
		return first, err
	}
	rest, err := database.listRunnableGeneratedAssetJobs(ctx, predicate+` AND assets.parameters_json LIKE ?`,
		append(append([]any{}, arguments...), `%"recipeVersion":"provider-%`), limit)
	if err != nil {
		return nil, err
	}
	result := bloemAppendNewJobs(first, rest)
	if len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}
