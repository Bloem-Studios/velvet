import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  cancelOperationalJob,
  getOperationalJob,
  listOperationalJobEvents,
  listOperationalJobs,
  startSyntheticMediaJob,
} from '../jobsApi';

const job = {
  id: 'job-1',
  libraryId: 'library-1',
  type: 'synthetic_media',
  idempotencyKey: 'request-1',
  parentJobId: '',
  status: 'succeeded',
  progress: { current: 2, total: 2, unit: 'steps' },
  attempt: 1,
  maxAttempts: 3,
  cancellationRequestedAt: null,
  result: { synthetic: true },
  error: { code: '', message: '' },
  startedAt: '2026-08-10T12:00:00Z',
  completedAt: '2026-08-10T12:00:01Z',
  createdAt: '2026-08-10T12:00:00Z',
  updatedAt: '2026-08-10T12:00:01Z',
  subtasks: [],
};

const event = {
  id: 'event-1',
  jobId: job.id,
  sequence: 4,
  type: 'succeeded',
  status: 'succeeded',
  progress: job.progress,
  detail: { steps: 2 },
  createdAt: job.completedAt,
};

describe('jobsApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses bounded polling, cancellation, and acknowledged event routes', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(job), { status: 202 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ items: [job], nextCursor: null })))
      .mockResolvedValueOnce(new Response(JSON.stringify(job)))
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ items: [event], nextAfter: 4, hasMore: false }))
      )
      .mockResolvedValueOnce(new Response(JSON.stringify({ ...job, status: 'cancelled' })));
    vi.stubGlobal('fetch', fetchMock);

    await startSyntheticMediaJob('library-1', 'request-1');
    await listOperationalJobs('library-1', '', 'synthetic_media', null);
    await getOperationalJob('library-1', job.id);
    const events = await listOperationalJobEvents('library-1', job.id, 3);
    await cancelOperationalJob('library-1', job.id);

    expect(events.items[0].status).toBe(job.status);
    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(new URL(requests[1].url).pathname + new URL(requests[1].url).search).toBe(
      '/api/v1/libraries/library-1/jobs?limit=20&type=synthetic_media'
    );
    expect(new URL(requests[3].url).pathname + new URL(requests[3].url).search).toBe(
      '/api/v1/libraries/library-1/jobs/job-1/events?after=3&limit=100'
    );
    expect(requests[4].method).toBe('DELETE');
  });
});
