import { afterEach, describe, expect, it, vi } from 'vitest';

import { queryKeys } from '../../../platform/query/keys';

describe('Jellyfin scene query options', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('fetches a scene with an authenticated, cacheable query contract', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ Id: '42', Name: 'A scene' }),
    });
    vi.stubGlobal('fetch', fetchMock);

    const { jellyfinSceneQueryOptions } = await import('../jellyfinSceneQueryOptions');
    const options = jellyfinSceneQueryOptions({
      sceneId: '42',
      userId: 'viewer',
      accessToken: 'token',
    });

    expect(options.queryKey).toEqual(queryKeys.jellyfinScene({ sceneId: '42', userId: 'viewer' }));
    await expect(
      options.queryFn({ signal: new AbortController().signal } as never)
    ).resolves.toEqual({
      Id: '42',
      Name: 'A scene',
    });
    expect(fetchMock).toHaveBeenCalledWith('/jellyfin/Users/viewer/Items/42', {
      headers: {
        'Content-Type': 'application/json',
        'X-Emby-Token': 'token',
      },
      signal: expect.any(AbortSignal),
    });
  });

  it('loads related scenes only after the scene query has resolved', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        Items: [
          { Id: '42', Name: 'Current' },
          { Id: '43', Name: 'Up next' },
        ],
      }),
    });
    vi.stubGlobal('fetch', fetchMock);

    const { jellyfinRelatedScenesQueryOptions } = await import('../jellyfinSceneQueryOptions');
    const options = jellyfinRelatedScenesQueryOptions({
      sceneId: '42',
      isReady: true,
      studioId: 'studio-7',
      userId: 'viewer',
      accessToken: 'token',
    });

    expect(options.queryKey).toEqual(
      queryKeys.jellyfinRelatedScenes({ sceneId: '42', studioId: 'studio-7', userId: 'viewer' })
    );
    await expect(
      options.queryFn({ signal: new AbortController().signal } as never)
    ).resolves.toEqual([{ Id: '43', Name: 'Up next' }]);
    expect(fetchMock).toHaveBeenCalledWith(
      '/jellyfin/Users/viewer/Items?IncludeItemTypes=Video&Limit=10&SortBy=Random&StudioIds=studio-7',
      {
        headers: {
          'Content-Type': 'application/json',
          'X-Emby-Token': 'token',
        },
        signal: expect.any(AbortSignal),
      }
    );

    const deferredOptions = jellyfinRelatedScenesQueryOptions({
      sceneId: '42',
      isReady: false,
      studioId: null,
      userId: 'viewer',
      accessToken: 'token',
    });
    expect(deferredOptions.enabled).toBe(false);
  });
});
