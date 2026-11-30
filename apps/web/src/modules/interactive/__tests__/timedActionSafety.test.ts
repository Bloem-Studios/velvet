import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { PlaybackTimedActionResource } from '../../../platform/velvet/generated';
import { getPlaybackSessionManifest } from '../../../platform/velvet/timedActionsSdk';
import { tightenCapabilities, writeDeviceTuning } from '../deviceSettings';
import {
  limitTimedActionScript,
  registerTimedActionPlugin,
  selectTimedActionResources,
  TimedActionPlaybackController,
  type TimedActionDriver,
  type TimedActionDriverCapabilities,
} from '../timedActionPlugin';
import { useTimedActionPlugin } from '../useTimedActionPlugin';

vi.mock('../../../platform/velvet/timedActionsSdk', () => ({
  getPlaybackSessionManifest: vi.fn(),
  createTimedActionDeviceLink: vi.fn(),
}));

const resource = (
  overrides: Partial<PlaybackTimedActionResource> = {}
): PlaybackTimedActionResource => ({
  assetId: '018f4b37-3f0c-7d7f-a3a6-11503f7ce226',
  axis: 'stroke',
  url: '/api/v1/playback-sessions/s/resources/r1',
  contentType: 'application/prs.funscript+json',
  checksumSha256: 'a'.repeat(64),
  sizeBytes: 32,
  bindingOffsetMs: 0,
  parserVersion: 'funscript-v1',
  detectedVersion: '1.0',
  ...overrides,
});

const sessionId = '018f4b37-3f0c-7d7f-a3a6-11503f7ce228';
const source = `/api/v1/playback-sessions/${sessionId}/master.m3u8`;
const capabilities = (
  extra: Partial<TimedActionDriverCapabilities> = {}
): TimedActionDriverCapabilities => ({
  axes: new Set(['stroke']),
  minimumPosition: 0,
  maximumPosition: 100,
  maximumPositionChangePerSecond: 10_000,
  ...extra,
});

const fakeDriver = (overrides: Partial<TimedActionDriver> = {}) => {
  const driver = {
    id: 'app.test.safety',
    connect: vi.fn().mockResolvedValue(undefined),
    capabilities: () => capabilities({ rateScaling: true }),
    send: vi.fn().mockResolvedValue(undefined),
    stop: vi.fn().mockResolvedValue(undefined),
    disconnect: vi.fn().mockResolvedValue(undefined),
    ...overrides,
  };
  return driver;
};

const playingVideo = () => {
  const video = document.createElement('video');
  let paused = false;
  Object.defineProperty(video, 'currentTime', { value: 1, writable: true });
  Object.defineProperty(video, 'paused', { get: () => paused, configurable: true });
  return {
    video,
    setPaused: (value: boolean) => {
      paused = value;
    },
  };
};

let unregister: (() => void) | undefined;
const usePlugin = (driver: TimedActionDriver) => {
  const createDriver = vi.fn(() => driver);
  unregister = registerTimedActionPlugin({
    id: 'app.test.safety',
    name: 'Safety test',
    included: false,
    defaultEnabled: false,
    createDriver,
  });
  window.localStorage.setItem('velvet.interactive.plugin', 'app.test.safety');
  return createDriver;
};

describe('interactive playback safety', () => {
  beforeEach(() => {
    vi.mocked(getPlaybackSessionManifest).mockResolvedValue({
      sessionId,
      status: 'ready',
      masterManifestUrl: '/master.m3u8',
      timedActions: [resource()],
    });
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(
        async () =>
          new Response(
            JSON.stringify({
              actions: [
                { at: 0, pos: 10 },
                { at: 1500, pos: 90 },
                { at: 3000, pos: 10 },
              ],
            }),
            { status: 200 }
          )
      )
    );
  });

  afterEach(() => {
    unregister?.();
    unregister = undefined;
    window.localStorage.clear();
    vi.useRealTimers();
  });

  it('never connects without an explicit tap', async () => {
    const createDriver = usePlugin(fakeDriver());
    const { video } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => {
      video.dispatchEvent(new Event('play'));
      video.dispatchEvent(new Event('timeupdate'));
    });
    await Promise.resolve();
    expect(createDriver).not.toHaveBeenCalled();
    expect(getPlaybackSessionManifest).not.toHaveBeenCalled();
    expect(hook.result.current.status).toBe('idle');
    hook.unmount();
  });

  it('stops on pause, seeking, buffering and a hidden tab, and resumes once playing', async () => {
    const driver = fakeDriver();
    usePlugin(driver);
    const { video, setPaused } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.status).toBe('active'));
    for (const event of ['pause', 'seeking', 'waiting']) {
      driver.stop.mockClear();
      act(() => video.dispatchEvent(new Event(event)));
      await waitFor(() => expect(driver.stop).toHaveBeenCalled());
    }
    driver.stop.mockClear();
    Object.defineProperty(document, 'hidden', { value: true, configurable: true });
    act(() => document.dispatchEvent(new Event('visibilitychange')));
    await waitFor(() => expect(driver.stop).toHaveBeenCalled());
    Object.defineProperty(document, 'hidden', { value: false, configurable: true });

    setPaused(true);
    driver.send.mockClear();
    act(() => video.dispatchEvent(new Event('seeked')));
    await Promise.resolve();
    expect(driver.send).not.toHaveBeenCalled();
    setPaused(false);
    act(() => video.dispatchEvent(new Event('play')));
    act(() => video.dispatchEvent(new Event('playing')));
    await waitFor(() => expect(driver.send).toHaveBeenCalled());
    hook.unmount();
  });

  it('stops and disconnects when the server policy turns off', async () => {
    const driver = fakeDriver();
    usePlugin(driver);
    const { video } = playingVideo();
    const hook = renderHook(({ allowed }) => useTimedActionPlugin(video, source, allowed), {
      initialProps: { allowed: true },
    });
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.status).toBe('active'));
    hook.rerender({ allowed: false });
    await waitFor(() => expect(driver.disconnect).toHaveBeenCalled());
    expect(driver.stop).toHaveBeenCalled();
    expect(hook.result.current.available).toBe(false);
    hook.unmount();
  });

  it('drops the device when a command is not acknowledged within a second', async () => {
    const driver = fakeDriver({ send: vi.fn(() => new Promise<void>(() => undefined)) });
    usePlugin(driver);
    const { video } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(driver.send).toHaveBeenCalled());
    await waitFor(() => expect(hook.result.current.status).toBe('error'), { timeout: 2_500 });
    expect(driver.stop).toHaveBeenCalled();
    expect(driver.disconnect).toHaveBeenCalled();
    hook.unmount();
  });

  it('holds output at other speeds when the driver cannot scale timing', async () => {
    const driver = fakeDriver({ capabilities: () => capabilities({ rateScaling: false }) });
    usePlugin(driver);
    const { video } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.status).toBe('active'));
    driver.stop.mockClear();
    act(() => {
      Object.defineProperty(video, 'playbackRate', { value: 1.5, configurable: true });
      video.dispatchEvent(new Event('ratechange'));
    });
    await waitFor(() => expect(hook.result.current.status).toBe('held'));
    expect(driver.stop).toHaveBeenCalled();
    driver.send.mockClear();
    act(() => video.dispatchEvent(new Event('timeupdate')));
    await Promise.resolve();
    expect(driver.send).not.toHaveBeenCalled();
    act(() => {
      Object.defineProperty(video, 'playbackRate', { value: 1, configurable: true });
      video.dispatchEvent(new Event('ratechange'));
    });
    await waitFor(() => expect(hook.result.current.status).toBe('active'));
    await waitFor(() => expect(driver.send).toHaveBeenCalled());
    hook.unmount();
  });

  it('uploads a limited script to scheduled drivers and plays it with the latency offset', async () => {
    const load = vi.fn().mockResolvedValue(undefined);
    const play = vi.fn().mockResolvedValue(undefined);
    const driver = fakeDriver({
      capabilities: () => capabilities({ mode: 'schedule', rateScaling: true }),
      load,
      play,
    });
    usePlugin(driver);
    writeDeviceTuning('app.test.safety', { latencyMs: 40, maximumPosition: 50 });
    const { video } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(play).toHaveBeenCalled());
    const [tracks] = load.mock.calls[0];
    expect(tracks[0].actions.map((action: { pos: number }) => action.pos)).toEqual([10, 50, 10]);
    // The limits changed the script, so the device may not fetch the server copy.
    expect(tracks[0].resource).toBeUndefined();
    expect(play).toHaveBeenCalledWith(1040, 1, expect.any(AbortSignal));
    expect(driver.send).not.toHaveBeenCalled();
    hook.unmount();
  });

  it('offers variants and plays the chosen one', async () => {
    vi.mocked(getPlaybackSessionManifest).mockResolvedValue({
      sessionId,
      status: 'ready',
      masterManifestUrl: '/master.m3u8',
      timedActions: [
        resource({ variant: 'soft', label: 'Soft', isDefault: false, url: '/r/soft' }),
        resource({ variant: '', label: '', isDefault: true, url: '/r/main' }),
      ],
    });
    usePlugin(fakeDriver());
    const { video } = playingVideo();
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.variants).toHaveLength(1));
    expect(hook.result.current.variants[0].selected).toBe('');
    expect(vi.mocked(fetch).mock.calls.at(-1)?.[0]).toBe('/r/main');
    act(() => hook.result.current.chooseVariant('stroke', 'soft'));
    await waitFor(() => expect(hook.result.current.variants[0]?.selected).toBe('soft'));
    expect(vi.mocked(fetch).mock.calls.at(-1)?.[0]).toBe('/r/soft');
    hook.unmount();
  });
});

describe('device limits', () => {
  it('lets users only tighten what the driver declares', () => {
    const declared = capabilities({
      minimumPosition: 10,
      maximumPosition: 90,
      maximumPositionChangePerSecond: 200,
    });
    const widened = tightenCapabilities(declared, {
      latencyMs: 0,
      minimumPosition: 0,
      maximumPosition: 100,
      maximumSpeed: 1000,
    });
    expect(widened).toMatchObject({
      minimumPosition: 10,
      maximumPosition: 90,
      maximumPositionChangePerSecond: 200,
    });
    const narrowed = tightenCapabilities(declared, {
      latencyMs: 0,
      minimumPosition: 30,
      maximumPosition: 60,
      maximumSpeed: 50,
    });
    expect(narrowed).toMatchObject({
      minimumPosition: 30,
      maximumPosition: 60,
      maximumPositionChangePerSecond: 50,
    });
  });

  it('limits script speed between actions', () => {
    const limited = limitTimedActionScript(
      [
        { at: 0, pos: 0 },
        { at: 100, pos: 100 },
      ],
      capabilities({ maximumPositionChangePerSecond: 200 })
    );
    expect(limited[1].pos).toBe(20);
  });

  it('picks the default variant unless one is chosen', () => {
    const items = [
      resource({ variant: 'soft', isDefault: false }),
      resource({ variant: 'intense', isDefault: true }),
    ];
    expect(selectTimedActionResources(items)[0].variant).toBe('intense');
    expect(selectTimedActionResources(items, { stroke: 'soft' })[0].variant).toBe('soft');
  });

  it('sends the next target and its duration to timed-move drivers, scaled by rate', async () => {
    const send = vi.fn().mockResolvedValue(undefined);
    const controller = new TimedActionPlaybackController(
      fakeDriver({
        send,
        capabilities: () => capabilities({ timedMoves: true, rateScaling: true }),
      }),
      [
        {
          axis: 'stroke',
          offsetMs: 0,
          actions: [
            { at: 0, pos: 0 },
            { at: 1000, pos: 100 },
          ],
        },
      ]
    );
    await controller.setRate(2, 0);
    await controller.seek(0.5);
    expect(send).toHaveBeenLastCalledWith('stroke', 100, expect.any(AbortSignal), {
      durationMs: 250,
    });
  });
});
