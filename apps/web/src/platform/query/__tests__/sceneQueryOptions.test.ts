// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../keys';

const listSceneViews = vi.fn(async () => ({
  total: 0,
  nextCursor: null,
  scenes: [],
}));

vi.mock('../../velvet/catalogViewModels', () => ({
  listSceneViews: (...args: unknown[]) => listSceneViews(...args),
}));

describe('scene query options', () => {
  it('builds the shared browse query contract for scenes routes and pages', async () => {
    const { sceneBrowseInfiniteQueryOptions } = await import('../sceneQueryOptions');

    const options = sceneBrowseInfiniteQueryOptions({
      perPage: 25,
      sortBy: 'date',
      direction: 'DESC',
      sceneFilter: {
        performers: { value: ['performer-1'], modifier: 'INCLUDES' },
        duration: { value: 1200, modifier: 'GREATER_THAN' },
        interactive: true,
      },
    });

    expect(options.queryKey).toEqual(
      queryKeys.scenes({
        perPage: 25,
        sortBy: 'date',
        direction: 'DESC',
        sceneFilter: {
          performers: { value: ['performer-1'], modifier: 'INCLUDES' },
          duration: { value: 1200, modifier: 'GREATER_THAN' },
          interactive: true,
        },
        query: undefined,
        watchedSceneIds: undefined,
        watchedSceneVisibility: undefined,
        source: 'velvet',
      })
    );
    expect(options.initialPageParam).toBeNull();

    await options.queryFn({
      pageParam: 'next-page',
      signal: new AbortController().signal,
      meta: undefined,
      queryKey: options.queryKey,
      client: {} as never,
      direction: 'forward',
    });

    expect(listSceneViews).toHaveBeenCalledWith(
      'next-page',
      undefined,
      expect.any(AbortSignal),
      25,
      {
        direction: 'desc',
        durationMinMs: 1_200_000,
        interactive: true,
        performerId: ['performer-1'],
        sort: 'created_at',
        studioId: undefined,
        tagId: undefined,
      }
    );
  });
});
