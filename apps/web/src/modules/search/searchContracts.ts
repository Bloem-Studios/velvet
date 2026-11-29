import type { SearchRouteSearchInput } from './searchRoute';
import type { SearchPaginationState } from './searchClient';
import { t } from '@lingui/core/macro';

export type SearchResultKind = 'scene' | 'performer' | 'studio' | 'tag' | 'search-all';
export type SearchBrowseResultKind = 'scenes' | 'performers' | 'studios' | 'tags';

export interface SearchResult {
  kind: SearchResultKind;
  id: string;
  label: string;
  query?: string;
  thumbnailUrl?: string | null;
  raw: unknown;
}

export type SearchNavigationIntent =
  | { type: 'route'; to: '/scene/$id'; params: { id: string } }
  | { type: 'route'; to: '/performer/$id'; params: { id: string } }
  | { type: 'route'; to: '/studio/$id'; params: { id: string } }
  | { type: 'route'; to: '/scenes'; search: { tags: string } }
  | {
      type: 'route';
      to: '/scenes' | '/performers' | '/studios' | '/categories';
      search?: { q: string };
    }
  | { type: 'route'; to: '/search'; search: SearchRouteSearchInput };

export interface SearchResultTotals {
  scenes: number;
  performers: number;
  studios: number;
  tags: number;
}

interface SearchResultTotalSource {
  scenes?: unknown[];
  performers?: unknown[];
  studios?: unknown[];
  tags?: unknown[];
  pagination?: Partial<SearchPaginationState>;
}

const SEARCH_BROWSE_ROUTES: Record<
  SearchBrowseResultKind,
  '/scenes' | '/performers' | '/studios' | '/categories'
> = {
  scenes: '/scenes',
  performers: '/performers',
  studios: '/studios',
  tags: '/categories',
};

function readString(input: Record<string, unknown>, keys: string[]): string | undefined {
  for (const key of keys) {
    const value = input[key];
    if (typeof value === 'string' && value.trim()) {
      return value;
    }
  }
  return undefined;
}

function inferKind(input: Record<string, unknown>): SearchResultKind {
  const kind = input.kind ?? input.type;
  switch (kind) {
    case 'scene':
    case 'performer':
    case 'studio':
    case 'tag':
    case 'search-all':
      return kind;
    default:
      if ('title' in input) return 'scene';
      return 'search-all';
  }
}

export function normalizeSearchResult(input: unknown): SearchResult {
  if (!input || typeof input !== 'object') {
    return {
      kind: 'search-all',
      id: 'search-all',
      label: t`Search all`,
      raw: input,
    };
  }

  const record = input as Record<string, unknown>;
  const kind = inferKind(record);
  const id = readString(record, ['id']) ?? kind;
  const query = readString(record, ['query', 'q']);
  const label =
    readString(record, ['label', 'title', 'name']) ??
    (kind === 'search-all' && query ? `Search all for ${query}` : 'Search all');
  const thumbnailUrl = readString(record, ['thumbnailUrl', 'screenshot', 'image_path']);

  return {
    kind,
    id,
    label,
    query,
    thumbnailUrl: thumbnailUrl ?? null,
    raw: input,
  };
}

export function getSearchNavigationIntent(result: SearchResult): SearchNavigationIntent {
  switch (result.kind) {
    case 'scene':
      return { type: 'route', to: '/scene/$id', params: { id: result.id } };
    case 'performer':
      return { type: 'route', to: '/performer/$id', params: { id: result.id } };
    case 'studio':
      return { type: 'route', to: '/studio/$id', params: { id: result.id } };
    case 'tag':
      return { type: 'route', to: '/scenes', search: { tags: result.id } };
    case 'search-all':
    default:
      return { type: 'route', to: '/search', search: { q: result.query || result.label || '' } };
  }
}

export function getSearchBrowseNavigationIntent(
  kind: SearchBrowseResultKind,
  query: string
): SearchNavigationIntent {
  const trimmedQuery = query.trim();
  const basePath = SEARCH_BROWSE_ROUTES[kind];

  if (!trimmedQuery) {
    return { type: 'route', to: basePath };
  }

  return { type: 'route', to: basePath, search: { q: trimmedQuery } };
}

export function getSearchResultTotals(results: SearchResultTotalSource): SearchResultTotals {
  return {
    scenes: results.pagination?.scenes?.total ?? results.scenes?.length ?? 0,
    performers: results.pagination?.performers?.total ?? results.performers?.length ?? 0,
    studios: results.pagination?.studios?.total ?? results.studios?.length ?? 0,
    tags: results.pagination?.tags?.total ?? results.tags?.length ?? 0,
  };
}

export function getSearchTotalResults(totals: SearchResultTotals): number {
  return totals.scenes + totals.performers + totals.studios + totals.tags;
}

export function getSearchResultLabel(result: SearchResult): string {
  return result.label;
}
