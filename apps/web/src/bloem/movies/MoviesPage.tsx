import React, { useMemo, useState } from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import { infiniteQueryOptions, useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { MagnifyingGlassIcon } from '@heroicons/react/24/outline';
import { plural, t } from '@lingui/core/macro';

import BrowsePageHeader from '../../components/BrowsePageHeader';
import LoadErrorState from '../../components/LoadErrorState';
import { useSettings } from '../../app/context/SettingsProvider';
import { useSessionHistory } from '../../hooks/useSessionHistory';
import { requestedSceneBrowseLibrary } from '../../modules/browse/canonicalSceneBrowseQuery';
import { listCanonicalScenes } from '../../platform/velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../../platform/velvet/sdkTransport';
import {
  librariesQueryOptions,
  useResolvedLibraryId,
} from '../../platform/velvet/librarySelection';
import MoviePosterCard from './MoviePosterCard';
import { movieViewerFilters, type MovieViewerFilters } from './movieViewerFilters';
import { ContinuousScroll } from '../scroll/ContinuousScroll';
import { WindowedGrid } from '../grid/WindowedGrid';
import { ScenePlaceholderCard } from '../grid/sceneWindow';
import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

// Bloem: the Movies page, a poster grid over the library's scene list (a movie is a scene in a
// movie library). Search, sort and paging, plus the viewer's own content filters as upstream's
// Scenes page sends them. The list is read through the generated SDK directly because upstream's
// wrapper does not take the `release_date` sort.

type MovieSort = 'title' | 'release_date' | 'created_at' | 'duration';
const MOVIE_SORTS: readonly MovieSort[] = ['title', 'release_date', 'created_at', 'duration'];
const PAGE_SIZE = 48;
const SKELETON_COUNT = 12;

const gridClassName =
  'grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6';

const parseSort = (value: unknown): MovieSort =>
  MOVIE_SORTS.find((sort) => sort === value) ?? 'title';

// Bloem-owned key, kept here so upstream's key factory needs no seam (as bloemConfigQueryKey).
const moviesQueryKey = (
  libraryId: string,
  query: string,
  sort: MovieSort,
  filters: MovieViewerFilters
) => ['bloem', 'movies', libraryId, query, sort, filters] as const;

// One page of the movie list: by cursor (the ordinary grid's next pages) or as a windowed page (offset and
// snapshot; the first page is the windowed page at offset 0, which returns the snapshot).
const fetchMovies = (
  libraryId: string,
  query: string,
  sort: MovieSort,
  filters: MovieViewerFilters,
  page: { cursor?: string | null; offset?: number; snapshot?: string },
  signal?: AbortSignal
) =>
  callVelvetSdk(() =>
    listCanonicalScenes({
      path: { libraryId },
      query: {
        ...filters,
        limit: PAGE_SIZE,
        sort,
        // Titles A to Z; the rest newest or longest first.
        direction: sort === 'title' ? 'asc' : 'desc',
        ...(query ? { q: query } : {}),
        ...(page.cursor ? { cursor: page.cursor } : { offset: page.offset ?? 0 }),
        ...(page.snapshot ? { snapshot: page.snapshot } : {}),
      },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

const moviesQueryOptions = (
  libraryId: string,
  query: string,
  sort: MovieSort,
  filters: MovieViewerFilters
) =>
  infiniteQueryOptions({
    queryKey: moviesQueryKey(libraryId, query, sort, filters),
    queryFn: ({ signal, pageParam }) =>
      fetchMovies(libraryId, query, sort, filters, { cursor: pageParam }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (page) => page.nextCursor,
    enabled: Boolean(libraryId),
  });

const MoviesPage: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const librariesQuery = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(librariesQuery.data, requestedSceneBrowseLibrary(search));
  const query = typeof search.q === 'string' ? search.q : '';
  const sort = parseSort(search.sort);
  const [draft, setDraft] = useState<{ from: string; text: string }>({ from: query, text: query });
  // The box follows the address (back button, clear) but keeps what is being typed.
  const text = draft.from === query ? draft.text : query;
  const { vrFilter, contentCategory, excludedEntities, watchedSceneVisibility } = useSettings();
  const { history } = useSessionHistory();
  const filters = useMemo(
    () =>
      movieViewerFilters({
        vrFilter,
        contentCategory,
        excludedEntities,
        watchedSceneVisibility,
        viewedSceneIds: history.map((entry) => entry.id),
      }),
    [contentCategory, excludedEntities, history, vrFilter, watchedSceneVisibility]
  );
  const moviesQuery = useInfiniteQuery(moviesQueryOptions(libraryId, query, sort, filters));
  const movies = moviesQuery.data?.pages.flatMap((page) => page.items) ?? [];
  const total = moviesQuery.data?.pages[0]?.total ?? 0;
  const snapshot = moviesQuery.data?.pages[0]?.snapshot;

  const navigateTo = (next: { q?: string; sort?: MovieSort }) => {
    // Keep the rest of the address (`library`); a new search or sort starts at the first page.
    const merged: Record<string, unknown> = { ...search };
    delete merged.cursor;
    delete merged.page;
    for (const [key, value] of Object.entries(next)) {
      if (value) merged[key] = value;
      else delete merged[key];
    }
    void navigate({ to: '/scenes', search: merged as never });
  };

  if (librariesQuery.isLoading) {
    return (
      <div role="status" className="px-4 py-12 text-center text-sm text-pearl-500">
        {t`Loading library…`}
      </div>
    );
  }
  if (librariesQuery.isError) {
    return (
      <LoadErrorState
        title={t`The library could not be loaded.`}
        description={t`Check your connection and try again.`}
        retryLabel={t`Try Again`}
        onRetry={() => void librariesQuery.refetch()}
      />
    );
  }

  const countLabel = moviesQuery.data
    ? plural(total, { one: '# movie', other: '# movies' })
    : undefined;
  const controlClass =
    'min-h-[44px] rounded-md border border-noir-600 bg-noir-900 px-3 text-sm text-pearl-100';

  return (
    <div className="mx-auto min-h-full max-w-7xl px-4 py-8 pb-32 sm:px-6 lg:px-8">
      <BrowsePageHeader title={t`Movies`} countLabel={countLabel} />

      <div className="mt-5 flex flex-wrap items-end gap-3">
        <form
          role="search"
          className="flex min-w-0 flex-1 gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            navigateTo({ q: text.trim(), sort: search.sort ? sort : undefined });
          }}
        >
          <input
            type="search"
            aria-label={t`Search movies`}
            placeholder={t`Search movies`}
            value={text}
            onChange={(event) => setDraft({ from: query, text: event.target.value })}
            className={`${controlClass} min-w-0 flex-1 text-base sm:text-sm`}
          />
          <button
            type="submit"
            className="inline-flex min-h-[44px] items-center gap-2 rounded-md bg-crimson-600 px-4 text-sm font-medium text-white hover:bg-crimson-500"
          >
            <MagnifyingGlassIcon aria-hidden="true" className="h-4 w-4" />
            {t`Search`}
          </button>
        </form>
        <label className="text-xs font-medium text-pearl-400">
          <span className="sr-only">{t`Sort by`}</span>
          <select
            aria-label={t`Sort by`}
            value={sort}
            onChange={(event) => navigateTo({ q: query, sort: parseSort(event.target.value) })}
            className={`${controlClass} text-base sm:text-sm`}
          >
            <option value="title">{t`Title`}</option>
            <option value="release_date">{t`Year`}</option>
            <option value="created_at">{t`Date added`}</option>
            <option value="duration">{t`Duration`}</option>
          </select>
        </label>
      </div>

      {query && <p className="mt-5 text-sm text-pearl-400">{t`Results for “${query}”`}</p>}

      {moviesQuery.isLoading && (
        <div role="status" aria-busy="true" className="mt-5">
          <span className="sr-only">{t`Loading movies…`}</span>
          <ul aria-hidden="true" className={gridClassName}>
            {Array.from({ length: SKELETON_COUNT }, (_, index) => (
              <li key={index}>
                <div className="aspect-[2/3] animate-pulse rounded-lg bg-noir-800 motion-reduced:animate-none" />
                <div className="mt-2 h-4 w-3/4 rounded bg-noir-800" />
                <div className="mt-1 h-3 w-1/3 rounded bg-noir-800" />
              </li>
            ))}
          </ul>
        </div>
      )}
      {moviesQuery.isError && (
        <LoadErrorState
          title={t`The movies could not be loaded.`}
          description={t`Check your connection and try again.`}
          retryLabel={t`Retry`}
          onRetry={() => void moviesQuery.refetch()}
        />
      )}
      {moviesQuery.isSuccess && movies.length === 0 && (
        <div className="mt-8 rounded-lg border border-noir-700 bg-noir-850 p-8 text-center">
          <MagnifyingGlassIcon aria-hidden="true" className="mx-auto h-6 w-6 text-pearl-600" />
          <p className="mt-3 text-sm text-pearl-400">{t`No movies match this view.`}</p>
        </div>
      )}
      {/* A windowed grid (Silo's): the whole list is laid out from its total and only the rows on screen
          are in the DOM; the ordinary grid with Load more is the fallback. */}
      {movies.length > 0 && (
        <div className="mt-5">
          <WindowedGrid<CanonicalSceneListItem>
            enabled={Boolean(snapshot)}
            total={total}
            pageSize={PAGE_SIZE}
            firstPage={moviesQuery.data?.pages[0]?.items ?? []}
            pageQueryKey={[...moviesQueryKey(libraryId, query, sort, filters), snapshot]}
            fetchPage={(offset, signal) =>
              fetchMovies(libraryId, query, sort, filters, { offset, snapshot }, signal).then(
                (page) => page.items
              )
            }
            className={gridClassName}
            getKey={(movie) => movie.id}
            renderItem={(movie, index) => (
              <MoviePosterCard scene={movie} imagePriority={index < 6 ? 'high' : 'low'} />
            )}
            renderPlaceholder={() => <ScenePlaceholderCard aspect="aspect-[2/3]" />}
            estimateRowHeight={360}
            label={t`Movies`}
            fallback={
              <>
                <ul className={gridClassName}>
                  {movies.map((movie, index) => (
                    <li key={movie.id}>
                      <MoviePosterCard scene={movie} imagePriority={index < 6 ? 'high' : 'low'} />
                    </li>
                  ))}
                </ul>
                {moviesQuery.hasNextPage && (
                  <div className="mt-6 flex justify-center">
                    <button
                      type="button"
                      onClick={() => void moviesQuery.fetchNextPage()}
                      disabled={moviesQuery.isFetchingNextPage}
                      className="min-h-[44px] rounded-md border border-noir-600 px-5 text-sm text-pearl-200 hover:bg-noir-800 disabled:opacity-50"
                    >
                      {moviesQuery.isFetchingNextPage ? t`Loading…` : t`Load more`}
                    </button>
                  </div>
                )}
                <ContinuousScroll pager={moviesQuery} />
              </>
            }
          />
        </div>
      )}
    </div>
  );
};

export default MoviesPage;
