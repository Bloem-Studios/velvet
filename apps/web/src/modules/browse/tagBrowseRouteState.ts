import type { QueryClient } from '@tanstack/react-query';
import type { QueryKeyValue } from '../../platform/query/keys';
import { tagBrowseInfiniteQueryOptions } from '../../platform/query/tagQueryOptions';

type TagDirection = 'ASC' | 'DESC';
type TagFilterModifier = 'INCLUDES' | 'MATCHES_REGEX';

interface TagFilterCriterion<TValue extends QueryKeyValue> extends Record<string, QueryKeyValue> {
  value: TValue;
  modifier: TagFilterModifier;
}

export interface TagBrowseFilter extends Record<string, QueryKeyValue> {
  name?: TagFilterCriterion<string>;
}

export interface TagRouteSearch {
  query: string;
  sort: string;
  dir: TagDirection;
  letter: string;
}

export interface TagRouteSearchInput extends Record<string, unknown> {
  q?: string;
  sort?: string;
  dir?: string;
  letter?: string;
}

export const validateTagRouteSearch = (search: Record<string, unknown>): TagRouteSearchInput =>
  search;

const ALPHABET_LETTERS = new Set(['#', ...Array.from('ABCDEFGHIJKLMNOPQRSTUVWXYZ')]);

const getStringSearchValue = (value: unknown): string | undefined => {
  if (Array.isArray(value)) {
    return getStringSearchValue(value[0]);
  }

  return typeof value === 'string' ? value : undefined;
};

const normalizeDirection = (value: unknown): TagDirection => {
  const direction = getStringSearchValue(value)?.toUpperCase();
  return direction === 'ASC' || direction === 'DESC' ? direction : 'ASC';
};

const normalizeLetter = (value: unknown): string => {
  const letter = (getStringSearchValue(value) || '').toUpperCase();
  return ALPHABET_LETTERS.has(letter) ? letter : '';
};

export const parseTagRouteSearch = (search: Record<string, unknown>): TagRouteSearch => ({
  query: (getStringSearchValue(search.q) || '').trim(),
  sort: getStringSearchValue(search.sort) || 'name',
  dir: normalizeDirection(search.dir),
  letter: normalizeLetter(search.letter),
});

export const createTagRouteSearchInput = (searchParams: URLSearchParams): TagRouteSearchInput => {
  const search: TagRouteSearchInput = {};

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

export const createTagRouteSearchParams = (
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

export const buildTagBrowseFilter = (search: TagRouteSearch): TagBrowseFilter | undefined => {
  const filter: TagBrowseFilter = {};

  if (search.letter && !search.query) {
    filter.name =
      search.letter === '#'
        ? { value: '^[^A-Za-z]', modifier: 'MATCHES_REGEX' }
        : { value: `^${search.letter}`, modifier: 'MATCHES_REGEX' };
  }

  if (search.query) {
    filter.name = { value: search.query, modifier: 'INCLUDES' };
  }

  return Object.keys(filter).length > 0 ? filter : undefined;
};

export const createTagRouteQueryOptions = (search: TagRouteSearch, perPage = 100) =>
  tagBrowseInfiniteQueryOptions({
    perPage,
    sortBy: search.sort,
    direction: search.dir,
    tagFilter: buildTagBrowseFilter(search),
  });

export const preloadTagRoute = async (
  queryClient: QueryClient,
  search: TagRouteSearch
): Promise<void> => {
  await queryClient.prefetchInfiniteQuery(createTagRouteQueryOptions(search));
};
