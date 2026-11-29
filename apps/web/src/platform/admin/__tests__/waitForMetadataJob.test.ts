import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { getOperationalJob } from '../jobsApi';
import { MetadataJobFailure, waitForMetadataJob } from '../waitForMetadataJob';
import { VelvetSdkError } from '../../velvet/sdkTransport';

vi.mock('../jobsApi', () => ({ getOperationalJob: vi.fn() }));

const job = (status: string, error = { code: '', message: '' }) =>
  ({ id: 'job-1', status, error }) as never;
const throttled = (retryAfterMs?: number) =>
  new VelvetSdkError('Too many requests', 'rate_limited', {
    status: 429,
    method: 'GET',
    retryAfterMs,
  });

// A job's status read can fail for a moment (a gateway 429, a 5xx, a dropped connection) while
// the job runs on; only the job's own end decides the outcome.
describe('waitForMetadataJob', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => {
    vi.useRealTimers();
    vi.mocked(getOperationalJob).mockReset();
  });

  it('keeps reading through throttled and failed reads until the job succeeds', async () => {
    vi.mocked(getOperationalJob)
      .mockRejectedValueOnce(throttled(2_000))
      .mockRejectedValueOnce(
        new VelvetSdkError('Bad gateway', 'bad_gateway', { status: 502, method: 'GET' })
      )
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValueOnce(job('running'))
      .mockResolvedValueOnce(job('succeeded'));
    const waiting = waitForMetadataJob('library-1', 'job-1');
    await vi.advanceTimersByTimeAsync(1_999);
    // The server asked for two seconds: no second read before then.
    expect(getOperationalJob).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(30_000);
    await expect(waiting).resolves.toMatchObject({ status: 'succeeded' });
    expect(getOperationalJob).toHaveBeenCalledTimes(5);
  });

  it('backs off between reads of a long-running job', async () => {
    vi.mocked(getOperationalJob).mockResolvedValue(job('queued'));
    const waiting = waitForMetadataJob('library-1', 'job-1', undefined, 60_000);
    waiting.catch(() => undefined);
    await vi.advanceTimersByTimeAsync(60_000);
    // Every half second would be 120 reads a minute; backing off to five seconds is far fewer.
    expect(vi.mocked(getOperationalJob).mock.calls.length).toBeLessThan(20);
  });

  it('reports a failed job with its code and ID', async () => {
    vi.mocked(getOperationalJob).mockResolvedValue(
      job('failed', {
        code: 'upstream_unavailable',
        message: 'The metadata provider is temporarily unavailable.',
      })
    );
    const failure = await waitForMetadataJob('library-1', 'job-1').catch((error) => error);
    expect(failure).toBeInstanceOf(MetadataJobFailure);
    expect(failure).toMatchObject({ code: 'upstream_unavailable', jobId: 'job-1' });
  });

  it('still fails at once on a read that will not pass', async () => {
    vi.mocked(getOperationalJob).mockRejectedValue(
      new VelvetSdkError('Not found', 'job_not_found', { status: 404, method: 'GET' })
    );
    await expect(waitForMetadataJob('library-1', 'job-1')).rejects.toMatchObject({
      code: 'job_not_found',
    });
    expect(getOperationalJob).toHaveBeenCalledTimes(1);
  });
});
