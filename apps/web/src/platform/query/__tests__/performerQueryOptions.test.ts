// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../keys';

const listEntityViews = vi.fn(async () => ({ total: 0, entities: [], nextCursor: 'next' }));
vi.mock('../../velvet/catalogViewModels', () => ({
  listEntityViews: (...args: unknown[]) => listEntityViews(...args),
}));

describe('performer query options', () => {
  it('builds the shared browse query contract for performer routes and pages', async () => {
    const { performerBrowseInfiniteQueryOptions } = await import('../performerQueryOptions');

    const performerFilter = {
      name: { value: 'alex', modifier: 'INCLUDES' },
    } as const;

    const options = performerBrowseInfiniteQueryOptions({
      libraryId: 'lib-1',
      perPage: 25,
      sortBy: 'scene_count',
      direction: 'DESC',
      performerFilter,
    });

    expect(options.queryKey).toEqual(
      queryKeys.performers({
        libraryId: 'lib-1',
        perPage: 25,
        sortBy: 'scene_count',
        direction: 'DESC',
        source: 'velvet',
        performerFilter,
      })
    );
    expect(options.initialPageParam).toBeNull();

    await options.queryFn({
      pageParam: 'cursor-1',
      signal: new AbortController().signal,
      meta: undefined,
      queryKey: options.queryKey,
      client: {} as never,
      direction: 'forward',
    });

    expect(listEntityViews).toHaveBeenCalledWith(
      'performer',
      'cursor-1',
      expect.any(AbortSignal),
      25,
      'alex',
      'scene_count',
      { libraryId: 'lib-1', direction: 'desc' }
    );
  });
});
