import { describe, expect, it } from 'vitest';

import type { OperationalJob, OperationalJobEvent } from '../jobsApi';
import {
  applyOperationalJobEvent,
  applyOperationalJobEventToPages,
  mergeOperationalJobEvents,
} from '../operationalJobEvents';
import { pollingBackoff } from '../polling';

const job = {
  id: 'job-1',
  libraryId: 'library-1',
  status: 'running',
  progress: { current: 1, total: 2, unit: 'items' },
  completedAt: null,
  updatedAt: '2026-08-25T10:00:00Z',
} as OperationalJob;

const event = {
  jobId: 'job-1',
  sequence: 2,
  status: 'succeeded',
  progress: { current: 2, total: 2, unit: 'items' },
  createdAt: '2026-08-25T10:01:00Z',
} as OperationalJobEvent;

describe('operational job event reconciliation', () => {
  it('advances detail and list records to a terminal event', () => {
    expect(applyOperationalJobEvent(job, event)).toMatchObject({
      status: 'succeeded',
      progress: event.progress,
      completedAt: event.createdAt,
      updatedAt: event.createdAt,
    });
    expect(
      applyOperationalJobEventToPages([{ items: [job], nextCursor: null }], event)[0].items[0]
    ).toMatchObject({ status: 'succeeded', completedAt: event.createdAt });
  });

  it('deduplicates and orders reconnectable events', () => {
    expect(mergeOperationalJobEvents([{ ...event, sequence: 2 }], [{ ...event, sequence: 1 }])).toEqual([
      { ...event, sequence: 1 },
      { ...event, sequence: 2 },
    ]);
  });

  it('backs off reconciliation polling after failures', () => {
    expect(pollingBackoff(1_500, 0)).toBe(1_500);
    expect(pollingBackoff(1_500, 3)).toBe(12_000);
    expect(pollingBackoff(15_000, 8)).toBe(60_000);
  });
});
