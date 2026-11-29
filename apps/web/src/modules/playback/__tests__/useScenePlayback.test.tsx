import React from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';

const getSceneResume = vi.fn();
const listSceneMarkers = vi.fn();
const loadLocalPlaybackProgress = vi.fn(async () => [] as unknown[]);

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: async () => true,
}));
vi.mock('../../../platform/velvet/accountStateSdk', () => ({
  getSceneResume: (...args: unknown[]) => getSceneResume(...args),
  listAccountContinue: vi.fn(),
}));
vi.mock('../../user-data/localPlaybackProgress', () => ({
  loadLocalPlaybackProgress: (...args: unknown[]) => loadLocalPlaybackProgress(...args),
}));
vi.mock('../../../platform/velvet/canonicalScenesSdk', () => ({
  getCanonicalScene: vi.fn(),
  listSceneMarkers: (...args: unknown[]) => listSceneMarkers(...args),
}));

import { EMPTY_MARKERS_REFETCH_DELAYS_MS, useScenePlayback } from '../useScenePlayback';
import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';

const renderScenePlayback = (
  input: { handoffSeconds?: number; handoffKeepsSavedResume?: boolean; editionId?: string } = {}
) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(
    () =>
      useScenePlayback({
        sceneId: 'scene-1',
        libraryId: 'library-1',
        durationSeconds: 3600,
        surface: 'flat',
        ...input,
      }),
    { wrapper }
  );
};

describe('useScenePlayback start position', () => {
  beforeEach(() => {
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    listSceneMarkers.mockResolvedValue({ items: [] });
  });
  afterEach(() => {
    getSceneResume.mockReset();
    listSceneMarkers.mockReset();
    loadLocalPlaybackProgress.mockResolvedValue([]);
  });

  it('loads scene markers as chapters for the flat player', async () => {
    getSceneResume.mockResolvedValue(null);
    listSceneMarkers.mockResolvedValue({
      items: [
        {
          id: 'marker-1',
          title: 'Opening',
          startMs: 12_000,
          endMs: 18_000,
          artwork: { status: 'missing' },
          editionTimings: [],
        },
      ],
    });

    const { result } = renderScenePlayback({ editionId: 'edition-1' });
    await waitFor(() =>
      expect(result.current.chapters).toEqual([
        { id: 'marker-1', title: 'Opening', startTime: 12, endTime: 18, thumbnailUrl: undefined },
      ])
    );
    expect(listSceneMarkers).toHaveBeenCalledOnce();
  });

  it('picks up chapters a lookup queued on play adds, with a bounded refetch', async () => {
    getSceneResume.mockResolvedValue(null);
    const marker = {
      id: 'marker-1',
      title: 'Opening',
      startMs: 12_000,
      endMs: 18_000,
      artwork: { status: 'missing' },
      editionTimings: [],
    };
    listSceneMarkers.mockResolvedValueOnce({ items: [] }).mockResolvedValue({ items: [marker] });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    onTestFinished(() => {
      vi.useRealTimers();
    });

    const { result } = renderScenePlayback({ editionId: 'edition-1' });
    await waitFor(() => expect(listSceneMarkers).toHaveBeenCalledOnce());
    expect(result.current.chapters).toEqual([]);
    await vi.advanceTimersByTimeAsync(EMPTY_MARKERS_REFETCH_DELAYS_MS[0]);
    await waitFor(() => expect(result.current.chapters).toHaveLength(1));
    // Chapters arrived: no further refetch.
    await vi.advanceTimersByTimeAsync(10 * EMPTY_MARKERS_REFETCH_DELAYS_MS[0]);
    expect(listSceneMarkers).toHaveBeenCalledTimes(2);
  });

  it('backs off between refetches of a scene that still has no markers, then stops', async () => {
    getSceneResume.mockResolvedValue(null);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    onTestFinished(() => {
      vi.useRealTimers();
    });

    renderScenePlayback();
    await waitFor(() => expect(listSceneMarkers).toHaveBeenCalledOnce());
    // Each wait is longer than the one before, and none comes early.
    for (let index = 0; index < EMPTY_MARKERS_REFETCH_DELAYS_MS.length; index++) {
      const delay = EMPTY_MARKERS_REFETCH_DELAYS_MS[index];
      if (index > 0) expect(delay).toBeGreaterThan(EMPTY_MARKERS_REFETCH_DELAYS_MS[index - 1]);
      await vi.advanceTimersByTimeAsync(delay - 1_000);
      expect(listSceneMarkers).toHaveBeenCalledTimes(1 + index);
      await vi.advanceTimersByTimeAsync(1_000);
      await waitFor(() => expect(listSceneMarkers).toHaveBeenCalledTimes(2 + index));
    }
    // Never a loop: an hour later it has looked no more.
    await vi.advanceTimersByTimeAsync(60 * 60_000);
    expect(listSceneMarkers).toHaveBeenCalledTimes(1 + EMPTY_MARKERS_REFETCH_DELAYS_MS.length);
    expect(EMPTY_MARKERS_REFETCH_DELAYS_MS.length).toBeLessThanOrEqual(4);
  });

  it('starts at the saved position and lets playback move it on', async () => {
    getSceneResume.mockResolvedValue({ positionMs: 1_800_000, durationMs: 3_600_000 });

    const { result } = renderScenePlayback();

    await waitFor(() => expect(result.current.ready).toBe(true));
    expect(result.current.startSeconds).toBe(1800);
    expect(result.current.keepSavedResume).toBe(false);
  });

  it('starts at the beginning and saves normally when no position is saved', async () => {
    getSceneResume.mockResolvedValue(null);

    const { result } = renderScenePlayback();

    await waitFor(() => expect(result.current.ready).toBe(true));
    expect(result.current.startSeconds).toBeUndefined();
    expect(result.current.keepSavedResume).toBe(false);
  });

  it('never becomes ready with saving enabled when the saved position could not be read', async () => {
    getSceneResume.mockRejectedValue(
      new VelvetSdkError('Internal error', 'internal', { status: 500, method: 'GET' })
    );

    // Fake timers step through the read retries' backoff instead of waiting for it.
    vi.useFakeTimers({ shouldAdvanceTime: true });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const { result } = renderScenePlayback();
    const seen: Array<{ ready: boolean; keepSavedResume: boolean }> = [];
    const observe = () =>
      seen.push({ ready: result.current.ready, keepSavedResume: result.current.keepSavedResume });
    for (let step = 0; step < 20 && !result.current.ready; step++) {
      observe();
      await vi.advanceTimersByTimeAsync(50);
    }
    observe();
    expect(result.current.ready).toBe(true);

    expect(result.current.startSeconds).toBeUndefined();
    expect(result.current.keepSavedResume).toBe(true);
    expect(seen.filter((state) => state.ready && !state.keepSavedResume)).toEqual([]);
  });

  it('keeps a session that read this browser’s position out of Velvet Core', async () => {
    getSceneResume.mockRejectedValue(
      new VelvetSdkError('Unavailable', 'user_data_unavailable', { status: 503, method: 'GET' })
    );
    loadLocalPlaybackProgress.mockResolvedValue([
      { sceneId: 'scene-1', positionSeconds: 600, durationSeconds: 3600, completed: false },
    ]);

    const { result } = renderScenePlayback();

    await waitFor(() => expect(result.current.ready).toBe(true));
    expect(result.current.startSeconds).toBe(600);
    expect(result.current.keepSavedResume).toBe(true);
  });

  it('starts at the mini-player handoff without reading the saved position', () => {
    const { result } = renderScenePlayback({ handoffSeconds: 95 });

    expect(result.current.ready).toBe(true);
    expect(result.current.startSeconds).toBe(95);
    expect(result.current.keepSavedResume).toBe(false);
    expect(getSceneResume).not.toHaveBeenCalled();
  });

  it('keeps the saved position safe when the handed-off playback could not read it', () => {
    const { result } = renderScenePlayback({ handoffSeconds: 95, handoffKeepsSavedResume: true });

    expect(result.current.ready).toBe(true);
    expect(result.current.startSeconds).toBe(95);
    expect(result.current.keepSavedResume).toBe(true);
  });
});
