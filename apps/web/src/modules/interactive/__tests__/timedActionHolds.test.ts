import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { getPlaybackSessionManifest } from '../../../platform/velvet/timedActionsSdk';
import { registerTimedActionPlugin, type TimedActionDriver } from '../timedActionPlugin';
import { useTimedActionPlugin } from '../useTimedActionPlugin';

vi.mock('../../../platform/velvet/timedActionsSdk', () => ({
  getPlaybackSessionManifest: vi.fn(),
}));

const sessionId = '018f4b37-3f0c-7d7f-a3a6-11503f7ce228';
const source = `/api/v1/playback-sessions/${sessionId}/master.m3u8`;
const resource = (variant?: string, url = '/actions') => ({
  assetId: '018f4b37-3f0c-7d7f-a3a6-11503f7ce226',
  axis: 'stroke' as const,
  url,
  contentType: 'application/prs.funscript+json' as const,
  checksumSha256: 'a'.repeat(64),
  sizeBytes: 32,
  bindingOffsetMs: 0,
  parserVersion: 'funscript-v1',
  detectedVersion: '1.0',
  ...(variant === undefined ? {} : { variant, label: variant }),
});

let hidden = false;
let pluginId = 0;

const setup = async (options: { variants?: boolean; connectGate?: Promise<void> } = {}) => {
  vi.mocked(getPlaybackSessionManifest).mockResolvedValue({
    sessionId,
    status: 'ready',
    masterManifestUrl: '/master.m3u8',
    timedActions: options.variants
      ? [resource(undefined), resource('soft', '/actions-soft')]
      : [resource()],
  });
  const send = vi.fn().mockResolvedValue(undefined);
  const driver: TimedActionDriver = {
    id: 'app.test.holds',
    connect: vi.fn(() => options.connectGate ?? Promise.resolve()),
    capabilities: () => ({
      axes: new Set(['stroke']),
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: Number.MAX_SAFE_INTEGER,
      rateScaling: true,
    }),
    send,
    stop: vi.fn().mockResolvedValue(undefined),
    disconnect: vi.fn().mockResolvedValue(undefined),
  };
  const id = `app.test.holds-${++pluginId}`;
  const unregister = registerTimedActionPlugin({
    id,
    name: 'Holds',
    included: false,
    defaultEnabled: false,
    createDriver: () => driver,
  });
  window.localStorage.setItem('velvet.interactive.plugin', id);
  const video = document.createElement('video');
  let paused = false;
  Object.defineProperty(video, 'currentTime', { value: 0, writable: true });
  Object.defineProperty(video, 'paused', { get: () => paused, configurable: true });
  const hook = renderHook(() => useTimedActionPlugin(video, source));
  const fire = (event: string) => act(() => void video.dispatchEvent(new Event(event)));
  const setHidden = (next: boolean) => {
    hidden = next;
    act(() => void document.dispatchEvent(new Event('visibilitychange')));
  };
  const cleanup = () => {
    hook.unmount();
    unregister();
    window.localStorage.removeItem('velvet.interactive.plugin');
  };
  return {
    send,
    video,
    hook,
    fire,
    setHidden,
    cleanup,
    setPaused: (next: boolean) => (paused = next),
  };
};

const connect = () =>
  act(() => void window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
const settle = () => act(() => new Promise((resolve) => setTimeout(resolve, 120)));

describe('useTimedActionPlugin safety holds', () => {
  beforeEach(() => {
    hidden = false;
    Object.defineProperty(document, 'hidden', { get: () => hidden, configurable: true });
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(
        async () =>
          new Response(
            JSON.stringify({
              actions: [
                { at: 0, pos: 50 },
                { at: 1000, pos: 80 },
                { at: 2000, pos: 20 },
              ],
            }),
            { status: 200, headers: { 'content-type': 'application/prs.funscript+json' } }
          )
      )
    );
  });
  afterEach(() => {
    hidden = false;
  });

  it('keeps a hidden tab held through timeupdate, rate change and the tick', async () => {
    const t = await setup();
    connect();
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 50, expect.any(AbortSignal)));
    t.setHidden(true);
    t.send.mockClear();

    t.video.currentTime = 1.5;
    t.fire('timeupdate');
    t.video.playbackRate = 1.5;
    t.fire('ratechange');
    t.fire('playing');
    await settle();
    expect(t.send).not.toHaveBeenCalled();

    t.setHidden(false);
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 80, expect.any(AbortSignal)));
    t.cleanup();
  });

  it('does not start output when a connection finishes in a hidden tab', async () => {
    let finish: () => void = () => undefined;
    const t = await setup({ connectGate: new Promise<void>((resolve) => (finish = resolve)) });
    connect();
    await waitFor(() => expect(t.hook.result.current.status).toBe('connecting'));
    t.setHidden(true);
    await act(async () => finish());
    await waitFor(() => expect(t.hook.result.current.status).not.toBe('connecting'));
    t.video.currentTime = 1.5;
    t.fire('timeupdate');
    await settle();
    expect(t.send).not.toHaveBeenCalled();

    t.setHidden(false);
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 80, expect.any(AbortSignal)));
    t.cleanup();
  });

  it('holds while buffering until playback actually resumes', async () => {
    const t = await setup();
    connect();
    await waitFor(() => expect(t.send).toHaveBeenCalled());
    t.fire('waiting');
    t.send.mockClear();
    t.video.currentTime = 1.5;
    t.fire('timeupdate');
    t.fire('seeked');
    t.fire('play');
    await settle();
    expect(t.send).not.toHaveBeenCalled();

    t.fire('playing');
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 80, expect.any(AbortSignal)));
    t.cleanup();
  });

  it('holds while seeking and after a media error', async () => {
    const t = await setup();
    connect();
    await waitFor(() => expect(t.send).toHaveBeenCalled());
    t.fire('seeking');
    t.send.mockClear();
    t.video.currentTime = 1.5;
    t.fire('timeupdate');
    await settle();
    expect(t.send).not.toHaveBeenCalled();
    t.fire('seeked');
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 80, expect.any(AbortSignal)));

    t.fire('error');
    t.send.mockClear();
    t.video.currentTime = 2.5;
    t.fire('timeupdate');
    t.fire('seeked');
    t.fire('play');
    await settle();
    expect(t.send).not.toHaveBeenCalled();
    t.fire('playing');
    await waitFor(() => expect(t.send).toHaveBeenCalledWith('stroke', 20, expect.any(AbortSignal)));
    t.cleanup();
  });

  it('does not move the device when a variant is chosen in a hidden tab', async () => {
    const t = await setup({ variants: true });
    connect();
    await waitFor(() => expect(t.hook.result.current.variants).toHaveLength(1));
    t.setHidden(true);
    t.send.mockClear();
    act(() => t.hook.result.current.chooseVariant('stroke', 'soft'));
    await waitFor(() => expect(t.hook.result.current.status).toBe('active'));
    await settle();
    expect(t.send).not.toHaveBeenCalled();

    t.setHidden(false);
    await waitFor(() => expect(t.send).toHaveBeenCalled());
    t.cleanup();
  });
});
