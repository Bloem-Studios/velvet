import type { QueryClient } from '@tanstack/react-query';
import type { QueryKeyValue } from '../../platform/query/keys';
import { studioBrowseInfiniteQueryOptions } from '../../platform/query/studioQueryOptions';

type StudioDirection = 'ASC' | 'DESC';
type StudioParentMode = 'all' | 'parent' | 'subsidiary';
type StudioFilterModifier = 'INCLUDES' | 'IS_NULL' | 'MATCHES_REGEX' | 'NOT_NULL';

interface StudioFilterCriterion<TValue extends QueryKeyValue>
  extends Record<string, QueryKeyValue> {
  value: TValue;
  modifier: StudioFilterModifier;
}

export interface StudioBrowseFilter extends Record<string, QueryKeyValue> {
  name?: StudioFilterCriterion<string>;
  parents?: StudioFilterCriterion<readonly QueryKeyValue[]>;
}

export interface StudioRouteSearch {
  query: string;
  sort: string;
  dir: StudioDirection;
  letter: string;
  parentMode: StudioParentMode;
  favoritesOnly: boolean;
}

export interface StudioRouteSearchInput extends Record<string, unknown> {
  q?: string;
  sort?: string;
  dir?: string;
  letter?: string;
  parent?: string;
  favorites?: string | boolean;
}

export const validateStudioRouteSearch = (
  search: Record<string, unknown>
): StudioRouteSearchInput => search;

const ALPHABET_LETTERS = new Set(['#', ...Array.from('ABCDEFGHIJKLMNOPQRSTUVWXYZ')]);

const getStringSearchValue = (value: unknown): string | undefined => {
  if (Array.isArray(value)) {
    return getStringSearchValue(value[0]);
  }

  return typeof value === 'string' ? value : undefined;
};

const normalizeDirection = (value: unknown): StudioDirection => {
  const direction = getStringSearchValue(value)?.toUpperCase();
  return direction === 'ASC' || direction === 'DESC' ? direction : 'ASC';
};

const normalizeBoolean = (value: unknown): boolean => {
  if (typeof value === 'boolean') {
    return value;
  }

  return getStringSearchValue(value) === 'true';
};

const normalizeLetter = (value: unknown): string => {
  const letter = (getStringSearchValue(value) || '').toUpperCase();
  return ALPHABET_LETTERS.has(letter) ? letter : '';
};

const normalizeParentMode = (value: unknown): StudioParentMode => {
  const parentMode = getStringSearchValue(value);
  return parentMode === 'parent' || parentMode === 'subsidiary' ? parentMode : 'all';
};

export const parseStudioRouteSearch = (search: Record<string, unknown>): StudioRouteSearch => ({
  query: (getStringSearchValue(search.q) || '').trim(),
  sort: getStringSearchValue(search.sort) || 'name',
  dir: normalizeDirection(search.dir),
  letter: normalizeLetter(search.letter),
  parentMode: normalizeParentMode(search.parent),
  favoritesOnly: normalizeBoolean(search.favorites),
});

export const createStudioRouteSearchInput = (
  searchParams: URLSearchParams
): StudioRouteSearchInput => {
  const search: StudioRouteSearchInput = {};

  searchParams.forEach((value, key) => {
    const existing = search[key];
    if (Array.isArray(existing)) {
      search[key] = [...existing, value];
      return;
    }

    search[key] = existing === undefined ? value : [existing, value];
  });

  return search;
};

export const createStudioRouteSearchParams = (
  current: URLSearchParams,
  updates: Record<string, string>
): URLSearchParams => {
  const next = new URLSearchParams(current);

  Object.entries(updates).forEach(([key, value]) => {
    if (value) {
      next.set(key, value);
      return;
    }

    next.delete(key);
  });

  return next;
};

export const buildStudioBrowseFilter = (
  search: StudioRouteSearch
): StudioBrowseFilter | undefined => {
  const filter: StudioBrowseFilter = {};

  if (search.letter && !search.query) {
    filter.name =
      search.letter === '#'
        ? { value: '^[0-9]', modifier: 'MATCHES_REGEX' }
        : { value: `^${search.letter}`, modifier: 'MATCHES_REGEX' };
  }

  if (search.query) {
    filter.name = { value: search.query, modifier: 'INCLUDES' };
  }

  if (search.parentMode === 'parent') {
    filter.parents = { value: [], modifier: 'IS_NULL' };
  }

  if (search.parentMode === 'subsidiary') {
    filter.parents = { value: [], modifier: 'NOT_NULL' };
  }

  return Object.keys(filter).length > 0 ? filter : undefined;
};

export const createStudioRouteQueryOptions = (search: StudioRouteSearch, perPage = 25) =>
  studioBrowseInfiniteQueryOptions({
    perPage,
    sortBy: search.sort,
    direction: search.dir,
    studioFilter: buildStudioBrowseFilter(search),
  });

export const preloadStudioRoute = async (
  queryClient: QueryClient,
  search: StudioRouteSearch
): Promise<void> => {
  await queryClient.prefetchInfiniteQuery(createStudioRouteQueryOptions(search));
};
