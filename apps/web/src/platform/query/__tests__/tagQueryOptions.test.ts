// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../keys';

const listEntityViews = vi.fn(async () => ({ total: 0, entities: [], nextCursor: 'next' }));
vi.mock('../../velvet/catalogViewModels', () => ({
  listEntityViews: (...args: unknown[]) => listEntityViews(...args),
}));

describe('tag query options', () => {
  it('builds the shared browse query contract for tag routes and pages', async () => {
    const { tagBrowseInfiniteQueryOptions } = await import('../tagQueryOptions');

    const tagFilter = {
      name: { value: 'latex', modifier: 'INCLUDES' },
    } as const;

    const options = tagBrowseInfiniteQueryOptions({
      perPage: 100,
      sortBy: 'performer_count',
      direction: 'DESC',
      tagFilter,
    });

    expect(options.queryKey).toEqual(
      queryKeys.tags({
        perPage: 100,
        sortBy: 'performer_count',
        direction: 'DESC',
        source: 'velvet',
        tagFilter,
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
      'tag',
      'cursor-1',
      expect.any(AbortSignal),
      100,
      'latex'
    );
  });
});
