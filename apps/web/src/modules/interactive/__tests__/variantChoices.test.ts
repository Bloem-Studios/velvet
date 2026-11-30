import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { PlaybackTimedActionResource } from '../../../platform/velvet/generated';
import * as choicesSdk from '../../../platform/velvet/timedActionChoicesSdk';
import { getPlaybackSessionManifest } from '../../../platform/velvet/timedActionsSdk';
import { registerTimedActionPlugin } from '../timedActionPlugin';
import { useTimedActionPlugin } from '../useTimedActionPlugin';
import { loadTimedActionChoices, saveTimedActionChoice } from '../variantChoices';

vi.mock('../../../platform/velvet/timedActionsSdk', () => ({
  getPlaybackSessionManifest: vi.fn(),
  createTimedActionDeviceLink: vi.fn(),
}));
vi.mock('../../../platform/velvet/timedActionChoicesSdk', () => ({
  timedActionChoicesAvailable: vi.fn(),
  getTimedActionChoices: vi.fn(),
  putTimedActionChoice: vi.fn(),
}));

const server = vi.mocked(choicesSdk);
const at = '2026-11-29T12:00:00Z';

beforeEach(() => {
  window.localStorage.clear();
  vi.clearAllMocks();
});

describe('variant choices', () => {
  it('stay in this browser when the server does not store them', async () => {
    server.timedActionChoicesAvailable.mockResolvedValue(false);
    await saveTimedActionChoice('scene-1', 'stroke', 'soft');
    await saveTimedActionChoice('scene-1', 'vibrate', '');
    expect(await loadTimedActionChoices('scene-1')).toEqual({ stroke: 'soft', vibrate: '' });
    expect(await loadTimedActionChoices('scene-2')).toEqual({});
    expect(server.putTimedActionChoice).not.toHaveBeenCalled();
    expect(server.getTimedActionChoices).not.toHaveBeenCalled();
  });

  it('sync through the user-data plugin when the server stores them', async () => {
    server.timedActionChoicesAvailable.mockResolvedValue(true);
    server.getTimedActionChoices.mockResolvedValue([
      { axis: 'stroke', variant: 'intense', updatedAt: at },
    ]);
    server.putTimedActionChoice.mockResolvedValue({
      axis: 'stroke',
      variant: 'soft',
      updatedAt: at,
    });
    await saveTimedActionChoice('scene-1', 'stroke', 'soft');
    expect(server.putTimedActionChoice).toHaveBeenCalledWith(
      expect.anything(),
      'scene-1',
      'stroke',
      'soft'
    );
    expect(window.localStorage.getItem('velvet.interactive.variants')).toBeNull();
    expect(await loadTimedActionChoices('scene-1')).toEqual({ stroke: 'intense' });
  });

  it('never fail playback', async () => {
    server.timedActionChoicesAvailable.mockResolvedValue(true);
    server.getTimedActionChoices.mockRejectedValue(new Error('down'));
    server.putTimedActionChoice.mockRejectedValue(new Error('down'));
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    await expect(loadTimedActionChoices('scene-1')).resolves.toEqual({});
    await expect(saveTimedActionChoice('scene-1', 'stroke', 'soft')).resolves.toBeUndefined();
    warn.mockRestore();
  });
});

describe('the player remembers the variant', () => {
  const sessionId = '018f4b37-3f0c-7d7f-a3a6-11503f7ce228';
  const source = `/api/v1/playback-sessions/${sessionId}/master.m3u8`;
  const resource = (
    overrides: Partial<PlaybackTimedActionResource>
  ): PlaybackTimedActionResource => ({
    assetId: '018f4b37-3f0c-7d7f-a3a6-11503f7ce226',
    axis: 'stroke',
    url: '/r/main',
    contentType: 'application/prs.funscript+json',
    checksumSha256: 'a'.repeat(64),
    sizeBytes: 32,
    bindingOffsetMs: 0,
    parserVersion: 'funscript-v1',
    detectedVersion: '1.0',
    ...overrides,
  });
  let unregister: (() => void) | undefined;

  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockImplementation(
          async () =>
            new Response(JSON.stringify({ actions: [{ at: 0, pos: 50 }] }), { status: 200 })
        )
    );
    vi.mocked(getPlaybackSessionManifest).mockResolvedValue({
      sessionId,
      status: 'ready',
      masterManifestUrl: '/master.m3u8',
      timedActions: [
        resource({ variant: 'soft', label: 'Soft', isDefault: false, url: '/r/soft' }),
        resource({ variant: '', isDefault: true, url: '/r/main' }),
      ],
    });
    unregister = registerTimedActionPlugin({
      id: 'app.test.choices',
      name: 'Choices test',
      included: false,
      defaultEnabled: false,
      createDriver: () => ({
        id: 'app.test.choices',
        connect: vi.fn().mockResolvedValue(undefined),
        capabilities: () => ({
          axes: new Set(['stroke'] as const),
          minimumPosition: 0,
          maximumPosition: 100,
          maximumPositionChangePerSecond: 10_000,
        }),
        send: vi.fn().mockResolvedValue(undefined),
        stop: vi.fn().mockResolvedValue(undefined),
        disconnect: vi.fn().mockResolvedValue(undefined),
      }),
    });
    window.localStorage.setItem('velvet.interactive.plugin', 'app.test.choices');
  });

  afterEach(() => {
    unregister?.();
    vi.unstubAllGlobals();
  });

  it('plays the saved variant and saves a new pick', async () => {
    server.timedActionChoicesAvailable.mockResolvedValue(true);
    server.getTimedActionChoices.mockResolvedValue([
      { axis: 'stroke', variant: 'soft', updatedAt: at },
    ]);
    server.putTimedActionChoice.mockResolvedValue({ axis: 'stroke', variant: '', updatedAt: at });
    const video = document.createElement('video');
    const hook = renderHook(() => useTimedActionPlugin(video, source, true, 'scene-1'));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.variants[0]?.selected).toBe('soft'));
    expect(server.getTimedActionChoices).toHaveBeenCalledWith(expect.anything(), 'scene-1');
    expect(vi.mocked(fetch).mock.calls.at(-1)?.[0]).toBe('/r/soft');
    act(() => hook.result.current.chooseVariant('stroke', ''));
    await waitFor(() => expect(hook.result.current.variants[0]?.selected).toBe(''));
    expect(server.putTimedActionChoice).toHaveBeenCalledWith(
      expect.anything(),
      'scene-1',
      'stroke',
      ''
    );
    hook.unmount();
  });

  it('does not ask without a scene', async () => {
    server.timedActionChoicesAvailable.mockResolvedValue(true);
    const video = document.createElement('video');
    const hook = renderHook(() => useTimedActionPlugin(video, source));
    act(() => hook.result.current.connect());
    await waitFor(() => expect(hook.result.current.variants).toHaveLength(1));
    expect(server.getTimedActionChoices).not.toHaveBeenCalled();
    hook.unmount();
  });
});
