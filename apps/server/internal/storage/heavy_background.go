package storage

import (
	"context"
	"strconv"
)

// HeavyBackgroundDimension is the threshold on either dimension of the
// decoded source frame. Stereo-packed files use the full frame FFmpeg
// decodes, including both eyes.
const HeavyBackgroundDimension = 5760

var heavyBackgroundSourceSQL = `EXISTS (SELECT 1 FROM media_inspections mi
	WHERE mi.blob_id = assets.blob_id AND (mi.width >= ` + strconv.Itoa(HeavyBackgroundDimension) +
	` OR mi.height >= ` + strconv.Itoa(HeavyBackgroundDimension) + `))`

func (database *Database) HeavyGeneratedAssetJob(ctx context.Context, jobID string) (bool, error) {
	var heavy bool
	err := database.sql.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM generated_assets assets
		WHERE assets.job_id = $1 AND `+heavyBackgroundSourceSQL+`)`, jobID).Scan(&heavy)
	return heavy, err
}

// CountHeavyBackgroundJobs counts the durable queue without moving its jobs
// or relying on how many the worker has offered for admission.
func (database *Database) CountHeavyBackgroundJobs(ctx context.Context) (int64, error) {
	var count int64
	err := database.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM operational_jobs jobs
		JOIN generated_assets assets ON assets.job_id=jobs.id
		WHERE jobs.job_type='generated_asset' AND jobs.status='queued' AND NOT jobs.`+interactiveAssetJobSQL+
		` AND NOT (assets.asset_type='thumbnail' AND (assets.parameters_json NOT LIKE $1 OR assets.parameters_json LIKE $2))
		AND `+heavyBackgroundSourceSQL, likeFragment(recipeVersionFragment), likeFragment(emptyRecipeVersionFragment)).Scan(&count)
	return count, err
}
