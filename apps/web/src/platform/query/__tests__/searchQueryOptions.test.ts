// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../keys';

vi.mock('../../../modules/search/searchClient', () => ({
  fetchSearchResults: vi.fn(async () => ({
    scenes: [],
    performers: [],
    studios: [],
    tags: [],
  })),
}));

describe('search query options', () => {
  it('uses the route search state for a cancellable, cacheable full-search request', async () => {
    const { fetchSearchResults } = await import('../../../modules/search/searchClient');
    const { searchResultsQueryOptions } = await import('../searchQueryOptions');
    const options = searchResultsQueryOptions({ query: 'room', tab: 'performers', page: 3 });
    const signal = new AbortController().signal;

    expect(options.queryKey).toEqual(
      queryKeys.searchResults({ libraryId: '', query: 'room', tab: 'performers', page: 3 })
    );

    await options.queryFn({ signal } as never);

    expect(fetchSearchResults).toHaveBeenCalledWith(
      {
        query: 'room',
        types: ['performers'],
        limit: 20,
        page: 3,
      },
      { signal }
    );
  });

  it('normalizes the all-results tab to its single first page', async () => {
    const { searchResultsQueryOptions } = await import('../searchQueryOptions');
    const options = searchResultsQueryOptions({ query: 'room', tab: 'all', page: 7 });

    expect(options.queryKey).toEqual(
      queryKeys.searchResults({ libraryId: '', query: 'room', tab: 'all', page: 1 })
    );
  });
});
