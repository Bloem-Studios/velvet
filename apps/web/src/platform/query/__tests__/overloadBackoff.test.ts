import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { queryClient } from '../client';
import { effectiveClientPolicyQueryOptions } from '../clientPolicyQueryOptions';
import { getGeneratedAssetContent, resolvePlaybackPlan } from '../../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../../velvet/sdkTransport';
import { librariesQueryOptions } from '../../velvet/librarySelection';

const readAsset = (signal?: AbortSignal) =>
  callVelvetSdk(() =>
    getGeneratedAssetContent({
      path: { libraryId: 'library-1', assetId: 'asset-1' },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

describe('safe-read overload recovery', () => {
  it('does not retry optional unavailable user-data reads', async () => {
    const fetcher = vi.fn(async () =>
      Response.json(
        { error: { code: 'user_data_unavailable', message: 'Unavailable' } },
        { status: 503 }
      )
    );
    vi.stubGlobal('fetch', fetcher);
    const settled = queryClient
      .fetchQuery({ queryKey: ['optional-data'], queryFn: () => readAsset() })
      .catch((error) => error);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(await settled).toMatchObject({ code: 'user_data_unavailable' });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-09-09T23:00:00Z'));
    vi.spyOn(Math, 'random').mockReturnValue(0.5);
  });
  afterEach(() => {
    queryClient.clear();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('waits for server timing plus jitter before recovering an overloaded read', async () => {
    const requests: number[] = [];
    vi.stubGlobal('fetch', async () => {
      requests.push(Date.now());
      return requests.length === 1
        ? Response.json(
            { error: { message: 'Busy' } },
            { status: 503, headers: { 'Retry-After': '2' } }
          )
        : new Response('asset', { headers: { 'Content-Type': 'image/jpeg' } });
    });
    const result = queryClient.fetchQuery({
      queryKey: ['retry-asset'],
      queryFn: ({ signal }) => readAsset(signal),
    });
    const settled = result.then(
      (data) => ({ data }),
      (error) => ({ error })
    );
    await vi.advanceTimersByTimeAsync(2000);
    expect(requests).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(250);
    expect(await settled).toMatchObject({ data: expect.any(Blob) });
    expect(requests[1] - requests[0]).toBe(2250);
  });

  it.each([
    [429, 'Wed, 09 Sep 2026 23:00:02 GMT', 2250],
    [429, '30', 30_000],
    [502, undefined, 1250],
    [503, 'not-a-delay', 1250],
    [504, '-2', 1250],
  ])('recovers status %s with retry guidance %s', async (status, timing, delay) => {
    const requests: number[] = [];
    vi.stubGlobal('fetch', async () => {
      requests.push(Date.now());
      return requests.length === 1
        ? new Response('busy', { status, headers: timing ? { 'Retry-After': timing } : {} })
        : new Response('asset');
    });
    const result = queryClient.fetchQuery({
      queryKey: ['retry-asset'],
      queryFn: () => readAsset(),
    });
    const settled = result.then(
      (data) => ({ data }),
      (error) => ({ error })
    );
    await vi.advanceTimersByTimeAsync(delay - 1);
    expect(requests).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(await settled).toHaveProperty('data');
    expect(requests[1] - requests[0]).toBe(delay);
  });

  it.each([
    [401, '2'],
    [403, '2'],
    [404, '2'],
    [422, '2'],
    [500, '2'],
    [429, '31'],
    [503, '999999999999999999999999999999999'],
    [503, '9'.repeat(400)],
    [503, 'Wed, 09 Sep 2026 23:01:00 GMT'],
  ])('does not retry status %s with retry guidance %s', async (status, timing) => {
    const fetcher = vi.fn(
      async () => new Response('busy', { status, headers: { 'Retry-After': timing } })
    );
    vi.stubGlobal('fetch', fetcher);
    const result = queryClient.fetchQuery({
      queryKey: ['retry-asset'],
      queryFn: () => readAsset(),
    });
    await expect(result).rejects.toMatchObject({ status });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it('stops after two retries on persistent overload', async () => {
    const requests: number[] = [];
    vi.stubGlobal('fetch', async () => {
      requests.push(Date.now());
      return new Response('busy', { status: 503 });
    });
    const result = queryClient.fetchQuery({
      queryKey: ['retry-asset'],
      queryFn: () => readAsset(),
    });
    const settled = result.catch((error) => error);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await settled).toMatchObject({ status: 503 });
    expect(requests.map((time) => time - requests[0])).toEqual([0, 1250, 3500]);
  });

  it('does not add automatic retries to mutations', async () => {
    const fetcher = vi.fn(async () => new Response('busy', { status: 503 }));
    vi.stubGlobal('fetch', fetcher);
    // Even an otherwise retryable GET is not replayed when used as a mutation.
    const mutation = queryClient
      .getMutationCache()
      .build(queryClient, { mutationFn: () => readAsset() });
    await expect(mutation.execute(undefined)).rejects.toMatchObject({ status: 503 });
    await vi.advanceTimersByTimeAsync(30_000);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it.each([
    ['library', 503, '31'],
    ['library', 403, '2'],
    ['policy', 503, '30'],
    ['policy', 403, '2'],
  ] as const)(
    'does not retry unsafe %s bootstrap failures (%s, %s)',
    async (kind, status, timing) => {
      const fetcher = vi.fn(
        async () => new Response('busy', { status, headers: { 'Retry-After': timing } })
      );
      vi.stubGlobal('fetch', fetcher);
      const result =
        kind === 'library'
          ? queryClient.fetchQuery(librariesQueryOptions())
          : queryClient.fetchQuery(effectiveClientPolicyQueryOptions('library-1', 'web'));
      const settled = result.catch((error) => error);
      await vi.advanceTimersByTimeAsync(31_000);
      expect(fetcher).toHaveBeenCalledTimes(1);
      expect(await settled).toBeInstanceOf(Error);
    }
  );

  it('cancels pending backoff without another HTTP request', async () => {
    const fetcher = vi.fn(
      async () => new Response('busy', { status: 503, headers: { 'Retry-After': '2' } })
    );
    vi.stubGlobal('fetch', fetcher);
    const result = queryClient.fetchQuery({
      queryKey: ['retry-asset'],
      queryFn: ({ signal }) => readAsset(signal),
    });
    const settled = result.catch((error) => error);
    await vi.advanceTimersByTimeAsync(100);
    await queryClient.cancelQueries({ queryKey: ['retry-asset'] });
    await vi.advanceTimersByTimeAsync(30_000);
    expect(await settled).toMatchObject({ revert: true });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it('never replays a playback-plan POST even when called as a query', async () => {
    const fetcher = vi.fn(
      async () => new Response('busy', { status: 503, headers: { 'Retry-After': '2' } })
    );
    vi.stubGlobal('fetch', fetcher);
    const result = queryClient.fetchQuery({
      queryKey: ['plan'],
      queryFn: () =>
        callVelvetSdk(() =>
          resolvePlaybackPlan({
            path: { sceneId: 'scene-1' },
            body: {
              capabilities: {
                containers: ['mp4'],
                videoCodecs: ['h264'],
                audioCodecs: ['aac'],
                maxWidth: 1920,
                maxHeight: 1080,
                maxBitrate: 10_000_000,
                projections: ['flat'],
                stereoLayouts: ['mono'],
                vrViewModes: [],
                preferredSourceIds: [],
                allowRemux: false,
                allowTranscode: false,
              },
            },
            throwOnError: true,
          })
        ),
    });
    await expect(result).rejects.toMatchObject({ status: 503, method: 'POST' });
    await vi.advanceTimersByTimeAsync(30_000);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
});
