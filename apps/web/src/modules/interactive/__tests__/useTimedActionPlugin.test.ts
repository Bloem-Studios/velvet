import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { getPlaybackSessionManifest } from '../../../platform/velvet/timedActionsSdk';
import { registerTimedActionPlugin, type TimedActionDriver } from '../timedActionPlugin';
import { useTimedActionPlugin } from '../useTimedActionPlugin';

vi.mock('../../../platform/velvet/timedActionsSdk', () => ({
  getPlaybackSessionManifest: vi.fn(),
}));

const manifest = {
  sessionId: '018f4b37-3f0c-7d7f-a3a6-11503f7ce228',
  status: 'ready' as const,
  masterManifestUrl: '/master.m3u8',
  timedActions: [
    {
      assetId: '018f4b37-3f0c-7d7f-a3a6-11503f7ce226',
      axis: 'stroke' as const,
      url: '/actions',
      contentType: 'application/prs.funscript+json' as const,
      checksumSha256: 'a'.repeat(64),
      sizeBytes: 32,
      bindingOffsetMs: 0,
      parserVersion: 'funscript-v1',
      detectedVersion: '1.0',
    },
  ],
};

describe('useTimedActionPlugin connection lifecycle', () => {
  beforeEach(() => {
    vi.mocked(getPlaybackSessionManifest).mockResolvedValue(manifest);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(
        async () =>
          new Response(JSON.stringify({ actions: [{ at: 0, pos: 50 }] }), {
            status: 200,
            headers: { 'content-type': 'application/prs.funscript+json' },
          })
      )
    );
  });

  it('does not load or connect a driver when server policy denies interactive devices', async () => {
    const createDriver = vi.fn();
    const unregister = registerTimedActionPlugin({
      id: 'app.test.policy-denied',
      name: 'Policy denied driver',
      included: false,
      defaultEnabled: false,
      createDriver,
    });
    window.localStorage.setItem('velvet.interactive.plugin', 'app.test.policy-denied');
    vi.mocked(getPlaybackSessionManifest).mockClear();
    const video = document.createElement('video');
    const source = `/api/v1/playback-sessions/${manifest.sessionId}/master.m3u8`;
    const hook = renderHook(() => useTimedActionPlugin(video, source, false));

    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
    await Promise.resolve();

    expect(getPlaybackSessionManifest).not.toHaveBeenCalled();
    expect(createDriver).not.toHaveBeenCalled();
    hook.unmount();
    unregister();
    window.localStorage.removeItem('velvet.interactive.plugin');
  });

  it('aborts a pending connection on Stop and reconnects only after another explicit Connect', async () => {
    const firstDisconnect = vi.fn().mockResolvedValue(undefined);
    const secondSend = vi.fn().mockResolvedValue(undefined);
    let createCount = 0;
    const createDriver = (): TimedActionDriver => {
      createCount += 1;
      if (createCount === 1) {
        return {
          id: 'app.test.interactive',
          connect: vi.fn(
            (signal: AbortSignal) =>
              new Promise<void>((_resolve, reject) =>
                signal.addEventListener(
                  'abort',
                  () => reject(new DOMException('cancelled', 'AbortError')),
                  { once: true }
                )
              )
          ),
          capabilities: () => ({
            axes: new Set(['stroke']),
            minimumPosition: 0,
            maximumPosition: 100,
            maximumPositionChangePerSecond: 100,
          }),
          send: vi.fn().mockResolvedValue(undefined),
          stop: vi.fn().mockResolvedValue(undefined),
          disconnect: firstDisconnect,
        };
      }
      return {
        id: 'app.test.interactive',
        connect: vi.fn().mockResolvedValue(undefined),
        capabilities: () => ({
          axes: new Set(['stroke']),
          minimumPosition: 0,
          maximumPosition: 100,
          maximumPositionChangePerSecond: 100,
        }),
        send: secondSend,
        stop: vi.fn().mockResolvedValue(undefined),
        disconnect: vi.fn().mockResolvedValue(undefined),
      };
    };
    const unregister = registerTimedActionPlugin({
      id: 'app.test.interactive',
      name: 'Test interactive',
      included: false,
      defaultEnabled: false,
      createDriver,
    });
    window.localStorage.setItem('velvet.interactive.plugin', 'app.test.interactive');
    const video = document.createElement('video');
    Object.defineProperty(video, 'currentTime', { value: 0, writable: true });
    Object.defineProperty(video, 'paused', { value: false, configurable: true });
    const source = `/api/v1/playback-sessions/${manifest.sessionId}/master.m3u8`;
    const hook = renderHook(() => useTimedActionPlugin(video, source));

    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
    await waitFor(() => expect(createCount).toBe(1));
    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-emergency-stop')));
    await waitFor(() => expect(firstDisconnect).toHaveBeenCalled());
    expect(secondSend).not.toHaveBeenCalled();

    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
    await waitFor(() =>
      expect(secondSend).toHaveBeenCalledWith('stroke', 50, expect.any(AbortSignal))
    );

    hook.unmount();
    unregister();
    window.localStorage.removeItem('velvet.interactive.plugin');
  });

  it('stops and disconnects a partially activated driver before allowing recovery', async () => {
    const failedStop = vi.fn().mockResolvedValue(undefined);
    const failedDisconnect = vi.fn().mockResolvedValue(undefined);
    const recoveredSend = vi.fn().mockResolvedValue(undefined);
    let createCount = 0;
    const unregister = registerTimedActionPlugin({
      id: 'app.test.failure-cleanup',
      name: 'Failure cleanup',
      included: false,
      defaultEnabled: false,
      createDriver: () => {
        createCount += 1;
        return {
          id: 'app.test.failure-cleanup',
          connect: vi.fn().mockResolvedValue(undefined),
          capabilities: () => ({
            axes: new Set(['stroke']),
            minimumPosition: 0,
            maximumPosition: 100,
            maximumPositionChangePerSecond: 100,
          }),
          send:
            createCount === 1
              ? vi.fn().mockRejectedValue(new Error('device rejected initial command'))
              : recoveredSend,
          stop: createCount === 1 ? failedStop : vi.fn().mockResolvedValue(undefined),
          disconnect: createCount === 1 ? failedDisconnect : vi.fn().mockResolvedValue(undefined),
        };
      },
    });
    window.localStorage.setItem('velvet.interactive.plugin', 'app.test.failure-cleanup');
    const video = document.createElement('video');
    Object.defineProperty(video, 'currentTime', { value: 0, writable: true });
    Object.defineProperty(video, 'paused', { value: false, configurable: true });
    const source = `/api/v1/playback-sessions/${manifest.sessionId}/master.m3u8`;
    const hook = renderHook(() => useTimedActionPlugin(video, source));

    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
    await waitFor(() => expect(failedDisconnect).toHaveBeenCalled());
    expect(failedStop).toHaveBeenCalled();

    act(() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect')));
    await waitFor(() => expect(recoveredSend).toHaveBeenCalled());

    hook.unmount();
    unregister();
    window.localStorage.removeItem('velvet.interactive.plugin');
  });
});
