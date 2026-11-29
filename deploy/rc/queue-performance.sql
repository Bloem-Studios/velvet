-- PostgreSQL maintenance for existing RC1 installations.
-- Run with psql -v ON_ERROR_STOP=1; do not wrap in a transaction:
-- CREATE INDEX CONCURRENTLY must run outside a transaction block.
SET lock_timeout = '3s';
SET statement_timeout = '120s';
CREATE INDEX CONCURRENTLY IF NOT EXISTS operational_jobs_runnable_order_idx
    ON operational_jobs (job_type, status, created_at, id);

ANALYZE scenes, editions, presentations, renditions, generated_assets,
    media_fingerprints, metadata_provider_refresh_targets, operational_jobs;

-- Both flags must be true. A failed concurrent build can leave an invalid index;
-- IF NOT EXISTS does not repair one. Investigate that case before rerunning.
SELECT indexrelid::regclass, indisvalid, indisready
FROM pg_index
WHERE indexrelid = 'operational_jobs_runnable_order_idx'::regclass;
