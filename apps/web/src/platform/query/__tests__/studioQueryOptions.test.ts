// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../keys';

const listEntityViews = vi.fn(async () => ({ total: 0, entities: [], nextCursor: 'next' }));
vi.mock('../../velvet/catalogViewModels', () => ({
  listEntityViews: (...args: unknown[]) => listEntityViews(...args),
}));

describe('studio query options', () => {
  it('builds the shared browse query contract for studio routes and pages', async () => {
    const { studioBrowseInfiniteQueryOptions } = await import('../studioQueryOptions');

    const studioFilter = {
      name: { value: 'vivid', modifier: 'INCLUDES' },
      parents: { value: [], modifier: 'IS_NULL' },
    } as const;

    const options = studioBrowseInfiniteQueryOptions({
      perPage: 25,
      sortBy: 'scene_count',
      direction: 'DESC',
      studioFilter,
    });

    expect(options.queryKey).toEqual(
      queryKeys.studios({
        perPage: 25,
        sortBy: 'scene_count',
        direction: 'DESC',
        source: 'velvet',
        studioFilter,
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
      'studio',
      'cursor-1',
      expect.any(AbortSignal),
      25,
      'vivid'
    );
  });
});
