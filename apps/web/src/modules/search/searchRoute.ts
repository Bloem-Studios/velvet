export type SearchTab = 'all' | 'scenes' | 'performers' | 'studios' | 'tags';

export interface SearchRouteSearchInput extends Record<string, unknown> {
  q?: string;
  tab?: string;
  targetId?: string;
  library?: string;
  page?: string;
}

export const validateSearchRouteSearch = (
  search: Record<string, unknown>
): SearchRouteSearchInput => search;

export const getSearchTab = (value: string | null): SearchTab => {
  switch (value) {
    case 'scenes':
    case 'performers':
    case 'studios':
    case 'tags':
      return value;
    default:
      return 'all';
  }
};

export const buildSearchUrl = (query: string, tab: SearchTab = 'all', page = 1) => {
  const params = new URLSearchParams();
  params.set('q', query.trim());

  if (tab !== 'all') {
    params.set('tab', tab);
  }

  if (page > 1) {
    params.set('page', String(page));
  }

  return `/search?${params.toString()}`;
};
