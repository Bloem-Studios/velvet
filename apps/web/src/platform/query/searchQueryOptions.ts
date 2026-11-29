import { queryOptions } from '@tanstack/react-query';
import { fetchSearchResults } from '../../modules/search/searchClient';
import type { SearchTab } from '../../modules/search/searchRoute';
import { queryKeys } from './keys';

export const SEARCH_RESULTS_PER_PAGE = 20;

interface SearchResultsQueryInput {
  query: string;
  tab: SearchTab;
  page: number;
}

const searchTypesForTab = (tab: SearchTab): Array<'scenes' | 'performers' | 'studios' | 'tags'> =>
  tab === 'all' ? ['scenes', 'performers', 'studios', 'tags'] : [tab];

export const searchResultsQueryOptions = ({ query, tab, page }: SearchResultsQueryInput) => {
  const normalizedPage = tab === 'all' ? 1 : Math.max(1, page);

  return queryOptions({
    queryKey: queryKeys.searchResults({ query, tab, page: normalizedPage }),
    queryFn: ({ signal }) =>
      fetchSearchResults(
        {
          query,
          types: searchTypesForTab(tab),
          limit: SEARCH_RESULTS_PER_PAGE,
          page: normalizedPage,
        },
        { signal }
      ),
  });
};
