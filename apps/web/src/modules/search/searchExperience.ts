import type { SearchResultsResponse } from './searchClient';
import { fetchSearchResults } from './searchClient';
import { getSearchTab, type SearchTab, buildSearchUrl } from './searchRoute';

export interface SearchExperienceQuery {
  query: string;
  tab: SearchTab;
  page?: number;
  itemsPerPage?: number;
}

export interface SearchExperienceRequestContext {
  signal?: AbortSignal;
}

const DEFAULT_SEARCH_LIMIT = 20;

export const resolveSearchExperienceStateFromQuery = (
  searchParams: URLSearchParams
): {
  query: string;
  tab: SearchTab;
  page: number;
  queryUrl: string;
} => {
  const query = searchParams.get('q') ?? '';
  const tab = getSearchTab(searchParams.get('tab'));
  const page = Math.max(1, Number(searchParams.get('page')) || 1);
  return {
    query,
    tab,
    page,
    queryUrl: buildSearchUrl(query, tab, page),
  };
};

export const getSearchTabTypes = (tab: SearchTab): string[] => {
  if (tab === 'all') {
    return ['scenes', 'performers', 'studios', 'tags'];
  }

  return [tab];
};

export const executeSearchExperienceQuery = async (
  { query, tab, page = 1, itemsPerPage = DEFAULT_SEARCH_LIMIT }: SearchExperienceQuery,
  { signal }: SearchExperienceRequestContext = {}
): Promise<SearchResultsResponse> => {
  if (!query.trim()) {
    return {
      scenes: [],
      performers: [],
      studios: [],
      tags: [],
    };
  }

  const types = getSearchTabTypes(tab);

  return fetchSearchResults(
    {
      query,
      types,
      limit: itemsPerPage,
      page,
    },
    { signal }
  );
};
