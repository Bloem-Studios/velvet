import type { OperationalJob } from './jobsApi';

export const jobTiming = (
  job: OperationalJob
): { perMinute: number; remainingMinutes: number | null } | null => {
  if (!job.startedAt || job.attempt > 1 || job.progress.current < 2) return null;
  const elapsed = Date.parse(job.completedAt ?? job.updatedAt) - Date.parse(job.startedAt);
  if (!Number.isFinite(elapsed) || elapsed < 1000) return null;
  const perMinute = (job.progress.current * 60_000) / elapsed;
  return {
    perMinute,
    remainingMinutes:
      job.status === 'running' && job.progress.total > job.progress.current
        ? (job.progress.total - job.progress.current) / perMinute
        : null,
  };
};
