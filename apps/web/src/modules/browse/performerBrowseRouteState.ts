import type { QueryClient } from '@tanstack/react-query';
import type { QueryKeyValue } from '../../platform/query/keys';
import { performerBrowseInfiniteQueryOptions } from '../../platform/query/performerQueryOptions';

type PerformerDirection = 'ASC' | 'DESC';
type PerformerFilterModifier = 'EQUALS' | 'INCLUDES' | 'IS_NULL' | 'MATCHES_REGEX';

interface PerformerFilterCriterion<TValue extends QueryKeyValue>
  extends Record<string, QueryKeyValue> {
  value: TValue;
  modifier: PerformerFilterModifier;
}

export interface PerformerBrowseFilter extends Record<string, QueryKeyValue> {
  name?: PerformerFilterCriterion<string>;
  country?: PerformerFilterCriterion<string>;
  ethnicity?: PerformerFilterCriterion<string>;
  eye_color?: PerformerFilterCriterion<string>;
  hair_color?: PerformerFilterCriterion<string>;
  death_year?: PerformerFilterCriterion<number>;
}

export interface PerformerRouteSearch {
  query: string;
  sort: string;
  dir: PerformerDirection;
  letter: string;
  gender: string[];
  country: string[];
  ethnicity: string[];
  eyeColor: string[];
  hairColor: string[];
  activeOnly: boolean;
  favoritesOnly: boolean;
}

export interface PerformerRouteSearchInput extends Record<string, unknown> {
  q?: string;
  sort?: string;
  dir?: string;
  letter?: string;
  gender?: string | string[];
  country?: string | string[];
  ethnicity?: string | string[];
  eye_color?: string | string[];
  hair_color?: string | string[];
  active?: string | boolean;
  favorites?: string | boolean;
}

export const validatePerformerRouteSearch = (
  search: Record<string, unknown>
): PerformerRouteSearchInput => search;

const ALPHABET_LETTERS = new Set(['#', ...Array.from('ABCDEFGHIJKLMNOPQRSTUVWXYZ')]);

const splitSearchList = (value: unknown): string[] => {
  if (Array.isArray(value)) {
    return value.flatMap(splitSearchList);
  }

  if (typeof value !== 'string') {
    return [];
  }

  return value.split(',').filter(Boolean);
};

const getStringSearchValue = (value: unknown): string | undefined => {
  if (Array.isArray(value)) {
    return getStringSearchValue(value[0]);
  }

  return typeof value === 'string' ? value : undefined;
};

const normalizeDirection = (value: unknown): PerformerDirection => {
  const direction = getStringSearchValue(value)?.toUpperCase();
  return direction === 'ASC' || direction === 'DESC' ? direction : 'DESC';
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

const escapeRegex = (value: string): string => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

const buildSingleOrRegexCriterion = (
  values: string[]
): PerformerFilterCriterion<string> | undefined => {
  if (values.length === 1) {
    return { value: values[0], modifier: 'EQUALS' };
  }

  if (values.length > 1) {
    return { value: values.map(escapeRegex).join('|'), modifier: 'MATCHES_REGEX' };
  }

  return undefined;
};

export const parsePerformerRouteSearch = (
  search: Record<string, unknown>
): PerformerRouteSearch => ({
  query: (getStringSearchValue(search.q) || '').trim(),
  sort: getStringSearchValue(search.sort) || 'created_at',
  dir: normalizeDirection(search.dir),
  letter: normalizeLetter(search.letter),
  gender: splitSearchList(search.gender),
  country: splitSearchList(search.country),
  ethnicity: splitSearchList(search.ethnicity),
  eyeColor: splitSearchList(search.eye_color),
  hairColor: splitSearchList(search.hair_color),
  activeOnly: normalizeBoolean(search.active),
  favoritesOnly: normalizeBoolean(search.favorites),
});

export const createPerformerRouteSearchInput = (
  searchParams: URLSearchParams
): PerformerRouteSearchInput => {
  const search: PerformerRouteSearchInput = {};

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

export const createPerformerRouteSearchParams = (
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

export const buildPerformerBrowseFilter = (
  search: PerformerRouteSearch
): PerformerBrowseFilter | undefined => {
  const filter: PerformerBrowseFilter = {};

  if (search.letter && !search.query) {
    filter.name =
      search.letter === '#'
        ? { value: '^[0-9]', modifier: 'MATCHES_REGEX' }
        : { value: `^${search.letter}`, modifier: 'MATCHES_REGEX' };
  }

  if (search.query) {
    filter.name = { value: search.query, modifier: 'INCLUDES' };
  }

  const country = buildSingleOrRegexCriterion(search.country);
  if (country) filter.country = country;

  const ethnicity = buildSingleOrRegexCriterion(search.ethnicity);
  if (ethnicity) filter.ethnicity = ethnicity;

  const eyeColor = buildSingleOrRegexCriterion(search.eyeColor);
  if (eyeColor) filter.eye_color = eyeColor;

  const hairColor = buildSingleOrRegexCriterion(search.hairColor);
  if (hairColor) filter.hair_color = hairColor;

  if (search.activeOnly) {
    filter.death_year = { value: 0, modifier: 'IS_NULL' };
  }

  return Object.keys(filter).length > 0 ? filter : undefined;
};

export const createPerformerRouteQueryOptions = (
  search: PerformerRouteSearch,
  libraryId: string,
  perPage = 25
) =>
  performerBrowseInfiniteQueryOptions({
    libraryId,
    perPage,
    sortBy: search.sort,
    direction: search.dir,
    performerFilter: buildPerformerBrowseFilter(search),
  });

export const preloadPerformerRoute = async (
  queryClient: QueryClient,
  search: PerformerRouteSearch,
  libraryId: string
): Promise<void> => {
  await queryClient.prefetchInfiniteQuery(createPerformerRouteQueryOptions(search, libraryId));
};
