import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

vi.mock('../../../platform/velvet/accountStateSdk', () => ({
  putSceneResume: vi.fn(async (): Promise<'saved' | 'unavailable'> => 'saved'),
}));

vi.mock('../../../platform/velvet/playbackLifecycleSdk', () => ({
  recordPlaybackActivity: vi.fn(async () => ({ sequence: 1, kind: 'progress' })),
  getPlaybackActivity: vi.fn(async () => undefined),
}));

const getDefaultVelvetLibraryId = vi.fn(async () => 'library-default');
const isSessionAuthenticated = vi.fn(async () => false);

vi.mock('../../../platform/velvet/catalogViewModels', () => ({
  getDefaultVelvetLibraryId: (...args: unknown[]) => getDefaultVelvetLibraryId(...args),
}));

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: (...args: unknown[]) => isSessionAuthenticated(...args),
  getAuthenticatedSessionUser: async () =>
    (await isSessionAuthenticated()) ? { id: 'viewer', sub: 'viewer' } : null,
}));

import { observeOfflineAccount } from '../../user-data/accountState';
import { accountSubject } from '../../../platform/query/accountSubject';
import { queryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { clearJellyfinSession, setJellyfinSession } from '../../jellyfin/jellyfinSession';
import {
  getLocalPlayCount,
  isPlaybackCompleted,
  playbackProgressStore,
  reportPlaybackStarted,
  reportPlaybackStopped,
  savePlaybackProgress,
} from '../playbackProgressReporting';
import {
  playbackProgressCollection,
  viewingHistoryCollection,
} from '../../user-data/localUserDataCollections';
import { putSceneResume } from '../../../platform/velvet/accountStateSdk';
import { recordPlaybackActivity } from '../../../platform/velvet/playbackLifecycleSdk';
import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';

describe('playback progress reporting', () => {
  beforeEach(() => observeOfflineAccount(null));
  it('silently skips unavailable plugin resume saves', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    vi.mocked(putSceneResume).mockRejectedValueOnce(
      new VelvetSdkError('Unavailable', 'user_data_unavailable', { status: 503, method: 'PUT' })
    );
    const warn = vi.spyOn(console, 'warn');
    await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-1' });
    expect(warn).not.toHaveBeenCalledWith(
      'Scene resume could not be synchronized.',
      expect.anything()
    );
  });
  afterEach(async () => {
    vi.restoreAllMocks();
    getDefaultVelvetLibraryId.mockClear();
    isSessionAuthenticated.mockReset();
    isSessionAuthenticated.mockResolvedValue(false);
    vi.mocked(putSceneResume).mockClear();
    queryClient.clear();
    playbackProgressStore.clear();
    await Promise.all(
      playbackProgressCollection.toArray.map((item) =>
        playbackProgressCollection.delete(item.sceneId)
      )
    );
    await Promise.all(
      viewingHistoryCollection.toArray.map((item) => viewingHistoryCollection.delete(item.id))
    );
    localStorage.clear();
    clearJellyfinSession();
  });

  it('refreshes active core playback reads after a successful write', async () => {
    global.fetch = vi.fn(async () => new Response('{}', { status: 200 }));
    const invalidateQueries = vi.spyOn(queryClient, 'invalidateQueries');

    await savePlaybackProgress('scene-1', 40, 100);

    expect(invalidateQueries).toHaveBeenCalledWith({
      queryKey: queryKeys.playbackProgressForSource('core'),
      refetchType: 'active',
    });
    expect(invalidateQueries).toHaveBeenCalledWith({
      queryKey: queryKeys.continueWatchingForSource('core'),
      refetchType: 'active',
    });
  });

  it('keeps local progress complete when no server-side user-data plugin is available', async () => {
    global.fetch = vi.fn(async () => new Response('{}', { status: 503 }));
    const invalidateQueries = vi.spyOn(queryClient, 'invalidateQueries');

    await savePlaybackProgress('scene-1', 40, 100);

    expect(playbackProgressStore.getSceneProgress('scene-1')).toMatchObject({
      positionSeconds: 40,
      durationSeconds: 100,
    });
    expect(invalidateQueries).toHaveBeenCalled();
  });

  it('keeps history and play count local when the personalization plugin is disabled', async () => {
    await reportPlaybackStarted('scene-local', 0, 100);
    await reportPlaybackStarted('scene-local', 10, 100);

    expect(getLocalPlayCount('scene-local')).toBe(2);
    expect(viewingHistoryCollection.toArray).toEqual(
      expect.arrayContaining([expect.objectContaining({ sceneId: 'scene-local', duration: 100 })])
    );
  });

  it('keeps previously saved progress when the first write happens after a reload', async () => {
    global.fetch = vi.fn(async () => new Response('{}', { status: 200 }));
    await savePlaybackProgress('scene-before-reload', 40, 100);
    await new Promise((resolve) => setTimeout(resolve, 0));

    vi.resetModules();
    const reloadedAccount = await import('../../user-data/accountState');
    reloadedAccount.observeOfflineAccount(null);
    const reloaded = await import('../playbackProgressReporting');
    await reloaded.savePlaybackProgress('scene-after-reload', 10, 100);
    await new Promise((resolve) => setTimeout(resolve, 0));

    vi.resetModules();
    const { playbackProgressCollection: persisted } =
      await import('../../user-data/localUserDataCollections');
    const saved = await persisted.toArrayWhenReady();
    expect(saved.map((record) => record.sceneId).sort()).toEqual([
      'scene-after-reload',
      'scene-before-reload',
    ]);
  });

  it('continues the shared lifecycle when browser-owned progress storage fails', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    vi.spyOn(playbackProgressCollection, 'insert').mockRejectedValueOnce(new Error('quota'));

    await expect(savePlaybackProgress('scene-quota', 40, 100)).resolves.toBeUndefined();

    expect(playbackProgressStore.getSceneProgress('scene-quota')).toMatchObject({
      positionSeconds: 40,
      durationSeconds: 100,
    });
    expect(warn).toHaveBeenCalledWith('Playback progress could not be saved locally.');
  });

  it.each([
    ['zero', 0],
    ['NaN', Number.NaN],
    ['infinite', Number.POSITIVE_INFINITY],
    ['negative', -5],
  ])('does not mark playback completed when the duration is %s', async (_label, duration) => {
    global.fetch = vi.fn(async () => new Response('{}', { status: 200 }));

    await savePlaybackProgress('scene-unknown-duration', 12, duration);

    expect(playbackProgressStore.getSceneProgress('scene-unknown-duration')?.completed).toBe(false);
    expect(isPlaybackCompleted(0, duration)).toBe(false);
  });

  it('marks playback completed at 90% of a known duration', () => {
    expect(isPlaybackCompleted(89, 100)).toBe(false);
    expect(isPlaybackCompleted(90, 100)).toBe(true);
    expect(isPlaybackCompleted(Number.NaN, 100)).toBe(false);
  });

  // TV mode (the in-app Jellyfin sign-in) keeps progress where every other Web session does:
  // Core resume for a signed-in browser, Browser-Stored Data otherwise.
  it('writes TV-mode resume to Core like any signed-in session, never to the Jellyfin adapter', async () => {
    setJellyfinSession({ accessToken: 'viewer:abcd', userId: 'user-1' });
    isSessionAuthenticated.mockResolvedValue(true);
    global.fetch = vi.fn(async () => new Response('{}', { status: 200 }));
    const invalidateQueries = vi.spyOn(queryClient, 'invalidateQueries');
    const context = { libraryId: 'library-1', sceneId: 'scene-1' };

    await reportPlaybackStarted('scene-1', 5, 100, context);
    await savePlaybackProgress('scene-1', 20, 100, context);
    await reportPlaybackStopped('scene-1', 40, 100, context);

    expect(vi.mocked(putSceneResume).mock.calls.map(([, , body]) => body)).toEqual([
      { positionMs: 5_000, durationMs: 100_000 },
      { positionMs: 20_000, durationMs: 100_000 },
      { positionMs: 40_000, durationMs: 100_000 },
    ]);
    expect(
      vi.mocked(global.fetch).mock.calls.filter(([url]) => String(url).includes('/jellyfin/'))
    ).toEqual([]);
    expect(invalidateQueries).toHaveBeenCalledWith({
      queryKey: queryKeys.continueWatchingForSource('core'),
      refetchType: 'active',
    });
  });

  it('keeps TV-mode progress in this browser without a signed-in session', async () => {
    setJellyfinSession({ accessToken: 'viewer:abcd', userId: 'user-1' });
    global.fetch = vi.fn(async () => new Response('{}', { status: 200 }));

    await savePlaybackProgress('scene-tv', 40, 100, { libraryId: 'library-1' });
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(putSceneResume).not.toHaveBeenCalled();
    expect(global.fetch).not.toHaveBeenCalled();
    expect(playbackProgressCollection.toArray).toEqual([
      expect.objectContaining({ sceneId: 'scene-tv', positionSeconds: 40 }),
    ]);
  });

  it('upserts Core resume with libraryId on start, progress, and stop', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    const context = { libraryId: 'library-1', sceneId: 'scene-1' };

    await reportPlaybackStarted('scene-1', 5, 100, context);
    await savePlaybackProgress('scene-1', 20, 100, context);
    await reportPlaybackStopped('scene-1', 40, 100, context);

    expect(putSceneResume).toHaveBeenCalledWith(
      'library-1',
      'scene-1',
      {
        positionMs: 5_000,
        durationMs: 100_000,
      },
      expect.any(Object)
    );
    expect(putSceneResume).toHaveBeenCalledWith(
      'library-1',
      'scene-1',
      {
        positionMs: 20_000,
        durationMs: 100_000,
      },
      expect.any(Object)
    );
    expect(putSceneResume).toHaveBeenCalledWith(
      'library-1',
      'scene-1',
      {
        positionMs: 40_000,
        durationMs: 100_000,
      },
      expect.any(Object)
    );
    expect(recordPlaybackActivity).not.toHaveBeenCalled();
  });

  it('does not upsert Core resume without a known libraryId', async () => {
    isSessionAuthenticated.mockResolvedValue(true);

    await savePlaybackProgress('scene-1', 20, 100);

    expect(putSceneResume).not.toHaveBeenCalled();
    expect(getDefaultVelvetLibraryId).not.toHaveBeenCalled();
  });

  it('does not substitute getDefaultVelvetLibraryId for Core resume', async () => {
    isSessionAuthenticated.mockResolvedValue(true);

    await reportPlaybackStarted('scene-1', 5, 100, { libraryId: 'library-scene' });
    await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-scene' });
    await reportPlaybackStopped('scene-1', 40, 100, { libraryId: 'library-scene' });

    expect(putSceneResume).toHaveBeenCalledWith(
      'library-scene',
      'scene-1',
      expect.any(Object),
      expect.any(Object)
    );
    expect(getDefaultVelvetLibraryId).not.toHaveBeenCalled();
  });

  const pluginResourceCalls = (fetchSpy: { mock: { calls: unknown[][] } }) =>
    fetchSpy.mock.calls.filter(([input]) =>
      String(input instanceof Request ? input.url : input).includes('/resources/')
    );

  it('does not dual-write plugin progress when signed in to Velvet Core', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-1' });

    expect(pluginResourceCalls(fetchSpy)).toEqual([]);
    expect(playbackProgressStore.getSceneProgress('scene-1')).toMatchObject({
      positionSeconds: 20,
      durationSeconds: 100,
    });
  });

  it('keeps signed-out progress in this browser and never in the plugin resource', async () => {
    isSessionAuthenticated.mockResolvedValue(false);
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    await savePlaybackProgress('scene-1', 20, 100);

    expect(pluginResourceCalls(fetchSpy)).toEqual([]);
    expect(playbackProgressCollection.get('scene-1')).toMatchObject({ positionSeconds: 20 });
  });

  it('keeps signed-in progress only in Velvet Core when user data is available', async () => {
    isSessionAuthenticated.mockResolvedValue(true);

    await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-1' });
    await reportPlaybackStopped('scene-1', 30, 100, { libraryId: 'library-1' });

    expect(putSceneResume).toHaveBeenCalledWith(
      'library-1',
      'scene-1',
      {
        positionMs: 30_000,
        durationMs: 100_000,
      },
      expect.any(Object)
    );
    expect(playbackProgressCollection.has('scene-1')).toBe(false);
  });

  it('keeps signed-in progress in this browser while user data is unavailable', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    observeOfflineAccount(accountSubject({ id: 'viewer', sub: 'viewer' }));
    vi.mocked(putSceneResume).mockResolvedValue('unavailable');

    await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-1' });
    await reportPlaybackStopped('scene-1', 30, 100, { libraryId: 'library-1' });

    const { loadLocalPlaybackProgress } = await import('../../user-data/localPlaybackProgress');
    expect(await loadLocalPlaybackProgress('unavailable')).toEqual([
      expect.objectContaining({ sceneId: 'scene-1', positionSeconds: 30 }),
    ]);
    vi.mocked(putSceneResume).mockResolvedValue('saved');
  });

  it('leaves the Core resume position alone when the scene page could not read it', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    const context = { libraryId: 'library-1', keepSavedResume: true };

    await reportPlaybackStarted('scene-kept', 0, 3600, context);
    await savePlaybackProgress('scene-kept', 2, 3600, context);
    await reportPlaybackStopped('scene-kept', 40, 3600, context);

    expect(putSceneResume).not.toHaveBeenCalled();
    expect(playbackProgressStore.getSceneProgress('scene-kept')).toMatchObject({
      positionSeconds: 40,
    });
    expect(getLocalPlayCount('scene-kept')).toBeGreaterThan(0);
  });

  it('preserves an unread Core resume after 18 seconds of active watching', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    observeOfflineAccount(accountSubject({ id: 'viewer', sub: 'viewer' }));

    await reportPlaybackStopped('scene-1', 18, 3600, {
      libraryId: 'library-1',
      keepSavedResume: true,
      activeWatchSeconds: 18,
    });

    expect(putSceneResume).not.toHaveBeenCalled();
    expect(playbackProgressStore.getSceneProgress('scene-1')?.positionSeconds).toBe(18);
  });

  it('never writes Core resume during a ghost session', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    localStorage.setItem('sessionMode', 'ghost');
    try {
      await savePlaybackProgress('scene-1', 20, 100, { libraryId: 'library-1' });
      await reportPlaybackStopped('scene-1', 40, 100, { libraryId: 'library-1' });
    } finally {
      localStorage.removeItem('sessionMode');
    }

    expect(putSceneResume).not.toHaveBeenCalled();
  });

  it('clamps Core resume writes so positionMs never exceeds durationMs', async () => {
    isSessionAuthenticated.mockResolvedValue(true);

    await savePlaybackProgress('scene-1', 120, 100, { libraryId: 'library-1' });

    expect(putSceneResume).toHaveBeenCalledWith(
      'library-1',
      'scene-1',
      {
        positionMs: 100_000,
        durationMs: 100_000,
      },
      expect.any(Object)
    );
  });

  it('players and reporting do not call getDefaultVelvetLibraryId for Core resume', () => {
    const here = dirname(fileURLToPath(import.meta.url));
    const reporting = readFileSync(resolve(here, '../playbackProgressReporting.ts'), 'utf8');
    expect(reporting).not.toContain('isOIDCAuthenticated');
    const sources = [
      reporting,
      readFileSync(resolve(here, '../../../components/NativeVideoPlayer.tsx'), 'utf8'),
      readFileSync(resolve(here, '../../../components/VidstackVideoPlayer.tsx'), 'utf8'),
    ];

    for (const source of sources) {
      expect(source).not.toContain('getDefaultVelvetLibraryId');
    }
  });
});
