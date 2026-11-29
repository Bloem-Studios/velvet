import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  getPlaybackActivity,
  recordPlaybackActivity,
} from '../../../platform/velvet/playbackLifecycleSdk';

import {
  playbackSessionIdFromSource,
  recordSessionPlaybackEvent,
  resetPlaybackLifecycleForTests,
} from '../playbackLifecycle';
import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';

vi.mock('../../../platform/velvet/playbackLifecycleSdk', () => ({
  getPlaybackActivity: vi.fn(),
  recordPlaybackActivity: vi.fn(),
}));

const flush = async () => {
  await Promise.resolve();
  await new Promise((resolve) => setTimeout(resolve, 0));
};

describe('normalized playback lifecycle', () => {
  afterEach(() => {
    resetPlaybackLifecycleForTests();
    vi.restoreAllMocks();
  });

  it('serializes started, progress, and stopped with reconnect-safe sequence state', async () => {
    const bodies: Array<Record<string, unknown>> = [];
    vi.mocked(getPlaybackActivity).mockResolvedValue({
      eventId: 'prior-event',
      sequence: 4,
      kind: 'progress',
      positionMs: 11_000,
      durationMs: 100_000,
      playbackRate: 1,
      reason: 'tick',
      occurredAt: new Date().toISOString(),
    });
    vi.mocked(recordPlaybackActivity).mockImplementation(async (_sessionId, body) => {
      bodies.push(body);
      return { ...body, occurredAt: new Date().toISOString() };
    });

    recordSessionPlaybackEvent('started', 'scene-1', 12, 100, { sessionId: 'session-1' });
    recordSessionPlaybackEvent('progress', 'scene-1', 13, 100, { sessionId: 'session-1' });
    recordSessionPlaybackEvent('stopped', 'scene-1', 14, 100, { sessionId: 'session-1' });
    await flush();

    expect(bodies.map(({ sequence, kind }) => ({ sequence, kind }))).toEqual([
      { sequence: 5, kind: 'progress' },
      { sequence: 6, kind: 'progress' },
      { sequence: 7, kind: 'stopped' },
    ]);
  });

  it('reads the playback session from a master manifest URL', () => {
    expect(playbackSessionIdFromSource('/api/v1/playback-sessions/session-1/master.m3u8')).toBe(
      'session-1'
    );
  });

  it('reloads the authoritative tail after a concurrent-client conflict', async () => {
    vi.mocked(getPlaybackActivity)
      .mockResolvedValueOnce({
        eventId: 'prior-event',
        sequence: 4,
        kind: 'progress',
        positionMs: 11_000,
        durationMs: 100_000,
        playbackRate: 1,
        reason: 'tick',
        occurredAt: new Date().toISOString(),
      })
      .mockResolvedValueOnce({
        eventId: 'concurrent-event',
        sequence: 8,
        kind: 'progress',
        positionMs: 20_000,
        durationMs: 100_000,
        playbackRate: 1,
        reason: 'tick',
        occurredAt: new Date().toISOString(),
      });
    const submissions: number[] = [];
    vi.mocked(recordPlaybackActivity).mockImplementation(async (_sessionId, body) => {
      submissions.push(body.sequence);
      if (submissions.length <= 2) {
        throw new VelvetSdkError('out of sequence', 'activity_conflict');
      }
      return { ...body, occurredAt: new Date().toISOString() };
    });

    recordSessionPlaybackEvent('progress', 'scene-1', 21, 100, { sessionId: 'session-1' });
    await flush();

    expect(submissions).toEqual([5, 5, 9]);
    expect(getPlaybackActivity).toHaveBeenCalledTimes(2);
  });
});
