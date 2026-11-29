// @vitest-environment node
import { describe, expect, it } from 'vitest';
import type { OperationalJob } from '../jobsApi';
import { jobTiming } from '../jobTiming';

describe('jobTiming', () => {
  const job = {
    startedAt: '2026-09-04T12:00:00Z',
    updatedAt: '2026-09-04T12:01:00Z',
    completedAt: null,
    attempt: 1,
    status: 'running',
    progress: { current: 10, total: 30, unit: 'files' },
  } as OperationalJob;
  it('estimates only this job from observed progress', () => {
    expect(jobTiming(job)).toEqual({ perMinute: 10, remainingMinutes: 2 });
  });
  it('does not invent estimates for retries or insufficient progress', () => {
    expect(jobTiming({ ...job, attempt: 2 })).toBeNull();
    expect(jobTiming({ ...job, progress: { ...job.progress, current: 0 } })).toBeNull();
    expect(jobTiming({ ...job, startedAt: 'invalid' })).toBeNull();
  });
});
