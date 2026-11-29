import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { homepageContinueWatching } from '../../../modules/homepage/homeFeed';
import { queryKeys } from '../keys';

const listAccountContinue = vi.fn();
const loadLocalPlaybackProgress = vi.fn();
const isSessionAuthenticated = vi.fn(async () => false);

vi.mock('../../velvet/accountStateSdk', () => ({
  listAccountContinue: (...args: unknown[]) => listAccountContinue(...args),
}));

vi.mock('../../../modules/user-data/localPlaybackProgress', () => ({
  loadLocalPlaybackProgress: (...args: unknown[]) => loadLocalPlaybackProgress(...args),
}));

vi.mock('../sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: (...args: unknown[]) => isSessionAuthenticated(...args),
}));

const continueWatchingSource = readFileSync(
  resolve(dirname(fileURLToPath(import.meta.url)), '../continueWatchingQueryOptions.ts'),
  'utf8'
);

const continueItem = {
  positionMs: 45_500,
  durationMs: 120_000,
  updatedAt: '2026-09-11T14:00:00.000Z',
  scene: {
    id: 'scene-core-1',
    libraryId: 'library-1',
    title: 'Feature',
    description: '',
    performers: [],
    studios: [],
    tags: [],
    durationMs: 120_000,
    width: 1920,
    height: 1080,
    isVr: false,
    interactive: false,
    createdAt: '2026-09-01T00:00:00.000Z',
    updatedAt: '2026-09-11T14:00:00.000Z',
    artworkState: 'ready' as const,
    artworkUrl: '/api/v1/libraries/library-1/generated-assets/asset-1/content',
  },
};

describe('continue watching query options', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    isSessionAuthenticated.mockResolvedValue(false);
    loadLocalPlaybackProgress.mockResolvedValue([
      {
        sceneId: 'local-scene',
        positionSeconds: 12,
        durationSeconds: 100,
        completed: false,
        updatedAt: 1_700_000_000,
      },
    ]);
    listAccountContinue.mockResolvedValue({ items: [continueItem], nextCursor: null });
  });

  it('does not import USER_DATA_EXTENSION_ID or user-data auth for the Core continue path', () => {
    expect(continueWatchingSource).not.toContain('USER_DATA_EXTENSION_ID');
    expect(continueWatchingSource).not.toContain('isOIDCAuthenticated');
    expect(continueWatchingSource).not.toContain('userDataManager');
  });

  it('loads signed-in Core continue from listAccountContinue, not local plugin progress', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    const { continueWatchingQueryOptions } = await import('../continueWatchingQueryOptions');
    const options = continueWatchingQueryOptions({ source: 'core' });

    expect(options.queryKey).toEqual(queryKeys.continueWatching('core', undefined));

    const result = await options.queryFn({
      signal: new AbortController().signal,
      meta: undefined,
      queryKey: options.queryKey,
      client: {} as never,
    });

    expect(listAccountContinue).toHaveBeenCalled();
    expect(loadLocalPlaybackProgress).not.toHaveBeenCalled();
    expect(result).toEqual([
      {
        sceneId: 'scene-core-1',
        scene: continueItem.scene,
        positionSeconds: 45.5,
        durationSeconds: 120,
        completed: false,
        updatedAt: Date.parse('2026-09-11T14:00:00.000Z') / 1000,
      },
    ]);
  });

  it('returns an empty rail when Core continue is empty', async () => {
    isSessionAuthenticated.mockResolvedValue(true);
    listAccountContinue.mockResolvedValue({ items: [], nextCursor: null });
    const { continueWatchingQueryOptions } = await import('../continueWatchingQueryOptions');

    await expect(
      continueWatchingQueryOptions({ source: 'core' }).queryFn({
        signal: new AbortController().signal,
        meta: undefined,
        queryKey: queryKeys.continueWatching('core'),
        client: {} as never,
      })
    ).resolves.toEqual([]);
  });

  it('keeps signed-out Core continue on local playback progress', async () => {
    const { continueWatchingQueryOptions } = await import('../continueWatchingQueryOptions');

    const result = await continueWatchingQueryOptions({ source: 'core' }).queryFn({
      signal: new AbortController().signal,
      meta: undefined,
      queryKey: queryKeys.continueWatching('core'),
      client: {} as never,
    });

    expect(listAccountContinue).not.toHaveBeenCalled();
    expect(loadLocalPlaybackProgress).toHaveBeenCalled();
    expect(result).toEqual([
      expect.objectContaining({ sceneId: 'local-scene', positionSeconds: 12 }),
    ]);
  });

  it('hides barely started browser scenes on Home and keeps their saved progress available', async () => {
    const progress = [
      ['short-below', 10, 600],
      ['short-above', 13, 600],
      ['long-below', 59, 7200],
      ['long-above', 61, 7200],
      ['short-exact', 12, 600],
      ['long-exact', 60, 7200],
      ['fraction-below', 12, 600.5],
      ['unknown-below', 59, 0],
      ['unknown-exact', 60, 0],
    ].map(([id, position, duration]) => ({
      sceneId: String(id),
      positionSeconds: Number(position),
      durationSeconds: Number(duration),
      completed: false,
      updatedAt: 1_700_000_000,
    }));
    loadLocalPlaybackProgress.mockResolvedValue(progress);
    const { continueWatchingQueryOptions } = await import('../continueWatchingQueryOptions');
    const options = continueWatchingQueryOptions({ source: 'core' });
    const saved = await options.queryFn({
      signal: new AbortController().signal,
      meta: undefined,
      queryKey: options.queryKey,
      client: {} as never,
    });
    expect(saved.map(({ sceneId }) => sceneId)).toEqual(progress.map(({ sceneId }) => sceneId));
    expect(
      homepageContinueWatching({
        progress: saved,
        pool: saved.map(({ sceneId }) => ({ id: sceneId, title: sceneId })),
        latestHistory: [],
        contentCategory: 'all',
        vrFilter: 'all',
      }).map(({ id }) => id)
    ).toEqual(['short-above', 'long-above', 'short-exact', 'long-exact', 'unknown-exact']);
  });
});
