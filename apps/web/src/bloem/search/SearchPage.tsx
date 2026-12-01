import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useSearch } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import { MagnifyingGlassIcon, XMarkIcon } from '@heroicons/react/24/outline';
import { plural, t } from '@lingui/core/macro';

import CanonicalSceneCard from '../../components/CanonicalSceneCard';
import { sceneGridClassName } from '../../components/sceneGridLayout';
import { useScopedClientPolicy } from '../../app/context/ClientPolicyProvider';
import { useSettings } from '../../app/context/SettingsProvider';
import { useSessionHistory } from '../../hooks/useSessionHistory';
import { saveCanonicalContinuation } from '../../modules/playback/continuationStore';
import { canonicalSceneBrowseRequest } from '../../modules/browse/canonicalSceneBrowseQuery';
import {
  listCatalogEntityDirectorySummary,
  type CatalogEntitySummaryPage,
} from '../../platform/admin/catalogEntitiesApi';
import {
  listCanonicalScenes,
  type CanonicalSceneListItem,
  type CanonicalSceneListOptions,
} from '../../platform/velvet/canonicalScenesSdk';
import {
  librariesQueryOptions,
  useResolvedLibraryId,
} from '../../platform/velvet/librarySelection';
import { contentCategoryParameter } from '../../utils/contentCategory';
import MoviePosterCard from '../movies/MoviePosterCard';
import { isMovieLibrary, useMovieLibraryConfig } from '../movieLibraries';
import { useSceneNoun } from '../movieNoun';
import { ScenePlaceholderCard, WindowedSceneGrid } from '../grid/sceneWindow';
import { firstWindowPage } from '../grid/sceneWindowPages';

// Bloem: the search page. One box, results as you type: the performers, studios and tags whose name
// matches (best match first: exact, then starting with it, then by scene count), and every scene where
// each word is in the title or a performer, studio or tag name, ranked by relevance (the server's
// `search` + `sort=relevance`), in the windowed grid. Upstream's catalog lookup (every kind, query modes,
// saved views) stays at /search?advanced=1.

const PAGE_SIZE = 50;
const ENTITY_LIMIT = 24;
const TYPING_DEBOUNCE_MS = 250;

type EntityKind = 'performer' | 'studio' | 'tag';
type SearchOptions = Omit<CanonicalSceneListOptions, 'sort'> & {
  search: string;
  sort: 'relevance';
};

// Bloem-owned keys, kept here so upstream's key factory needs no seam (as the Movies page's).
const searchEntitiesKey = (libraryId: string, kind: EntityKind, query: string, category: string) =>
  ['bloem', 'search', 'entities', libraryId, kind, query, category] as const;

/** The list wrapper's options type predates `search` and the `relevance` sort; the SDK passes them through. */
const asListOptions = (options: SearchOptions): CanonicalSceneListOptions =>
  options as unknown as CanonicalSceneListOptions;

const entityRank = (name: string, query: string): number => {
  const lower = name.toLowerCase();
  if (lower === query) return 0;
  if (lower.startsWith(query)) return 1;
  if (lower.split(/\s+/).some((word) => word.startsWith(query))) return 2;
  return 3;
};

const useEntityMatches = (libraryId: string, kind: EntityKind, query: string) => {
  const { contentCategory } = useSettings();
  const category = kind === 'performer' ? contentCategoryParameter(contentCategory) : undefined;
  const result = useQuery({
    queryKey: searchEntitiesKey(libraryId, kind, query, category ?? 'all'),
    queryFn: ({ signal }): Promise<CatalogEntitySummaryPage> =>
      listCatalogEntityDirectorySummary(libraryId, kind, signal, {
        q: query,
        limit: ENTITY_LIMIT,
        sort: 'sceneCount',
        direction: 'desc',
        ...(category ? { category } : {}),
      }),
    enabled: Boolean(libraryId && query.length >= 2),
    staleTime: 60_000,
  });
  const lower = query.toLowerCase();
  const items = useMemo(
    () =>
      [...(result.data?.items ?? [])].sort(
        (left, right) =>
          entityRank(left.name, lower) - entityRank(right.name, lower) ||
          right.sceneCount - left.sceneCount
      ),
    [result.data, lower]
  );
  return { items, total: result.data?.total ?? 0, isLoading: result.isLoading };
};

const EntityRow: React.FC<{
  title: string;
  kind: 'performer' | 'studio';
  items: ReturnType<typeof useEntityMatches>['items'];
  total: number;
}> = ({ title, kind, items, total }) => {
  if (items.length === 0) return null;
  return (
    <section className="mt-6" aria-label={title}>
      <h2 className="text-sm font-medium text-pearl-300">
        {title} <span className="font-normal text-pearl-500">({total})</span>
      </h2>
      <ul className="-mx-1 mt-3 flex gap-3 overflow-x-auto px-1 pb-2">
        {items.map((entity) => (
          <li key={entity.id} className="w-28 shrink-0">
            <Link
              to={kind === 'performer' ? '/performer/$id' : '/studio/$id'}
              params={{ id: entity.id }}
              className="group block rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
            >
              <div
                className={`flex aspect-square items-center justify-center overflow-hidden bg-noir-800 ${
                  kind === 'performer' ? 'rounded-full' : 'rounded-lg p-3'
                }`}
              >
                {entity.markUrl || entity.artworkUrl ? (
                  <img
                    src={(kind === 'studio' && entity.markUrl) || entity.artworkUrl}
                    alt=""
                    loading="lazy"
                    className={
                      kind === 'performer'
                        ? 'h-full w-full object-cover object-top transition-transform group-hover:scale-105'
                        : 'max-h-full max-w-full object-contain'
                    }
                  />
                ) : (
                  <span className="text-2xl font-semibold text-pearl-500" aria-hidden="true">
                    {entity.name.slice(0, 1).toUpperCase()}
                  </span>
                )}
              </div>
              <p className="mt-2 truncate text-center text-sm text-pearl-100 group-hover:text-white">
                {entity.name}
              </p>
              <p className="text-center text-xs text-pearl-500">
                {plural(entity.sceneCount, { one: '# scene', other: '# scenes' })}
              </p>
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
};

const SearchPage: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const query = typeof search.q === 'string' ? search.q.trim() : '';
  const library = typeof search.library === 'string' ? search.library : '';
  const librariesQuery = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(librariesQuery.data, library);
  const sceneNoun = useSceneNoun(libraryId);
  const { ids: movieLibraryIds } = useMovieLibraryConfig();
  const movies = isMovieLibrary(movieLibraryIds, libraryId);
  const clientPolicy = useScopedClientPolicy(libraryId);
  const { vrFilter, contentCategory, excludedEntities, watchedSceneVisibility } = useSettings();
  const { history } = useSessionHistory();

  // The box updates the address a moment after typing stops, so results follow as you type.
  const [text, setText] = useState(query);
  const typedFor = useRef(query);
  useEffect(() => {
    if (typedFor.current !== query) {
      typedFor.current = query;
      setText(query);
    }
  }, [query]);
  useEffect(() => {
    const next = text.trim();
    if (next === query) return;
    const timer = setTimeout(() => {
      typedFor.current = next;
      void navigate({
        to: '/search',
        search: {
          ...(next ? { q: next } : {}),
          ...(library ? { library } : {}),
        },
        replace: true,
      });
    }, TYPING_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [text, query, navigate, library]);

  // The viewer's own filters (content category, VR choice, hidden entities), as the Scenes page sends them.
  const viewerOptions = canonicalSceneBrowseRequest(
    {},
    {
      isAdmin: false,
      vrFilter,
      contentCategory,
      excludedEntities,
      watchedSceneVisibility,
      viewedSceneIds: history.map((entry) => entry.id),
    }
  ).sceneOptions;
  const options: SearchOptions = useMemo(
    () => ({
      ...viewerOptions,
      direction: 'desc',
      limit: PAGE_SIZE,
      sort: 'relevance',
      search: query,
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [JSON.stringify(viewerOptions), query]
  );
  const queryKey = useMemo(
    () => ['bloem', 'search', 'scenes', libraryId, options] as const,
    [libraryId, options]
  );
  const scenes = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      listCanonicalScenes(
        libraryId,
        null,
        undefined,
        signal,
        firstWindowPage(asListOptions(options))
      ),
    enabled: Boolean(libraryId && query.length >= 2),
    staleTime: 60_000,
  });
  const performers = useEntityMatches(libraryId, 'performer', query);
  const studios = useEntityMatches(libraryId, 'studio', query);
  const tags = useEntityMatches(libraryId, 'tag', query);

  const firstScenes = useRef<CanonicalSceneListItem[]>([]);
  firstScenes.current = scenes.data?.items ?? [];
  const openScene = useCallback((sceneId: string) => {
    saveCanonicalContinuation(
      firstScenes.current.map((item) => ({ canonicalSceneId: item.id, availability: 'available' })),
      sceneId
    );
  }, []);
  const renderScene = useCallback(
    (scene: CanonicalSceneListItem, index: number) =>
      movies ? (
        <MoviePosterCard scene={scene} imagePriority={index < 6 ? 'high' : 'low'} />
      ) : (
        <CanonicalSceneCard
          scene={scene}
          imagesAllowed={clientPolicy.imagesAllowed}
          imagePriority={index < 5 ? 'high' : 'low'}
          onOpen={openScene}
        />
      ),
    [movies, clientPolicy.imagesAllowed, openScene]
  );
  const gridClassName = movies
    ? 'grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6'
    : sceneGridClassName;
  const sceneTotal = scenes.data?.total ?? 0;
  const searching = query.length >= 2;
  const nothing =
    searching &&
    scenes.isSuccess &&
    sceneTotal === 0 &&
    !performers.isLoading &&
    !studios.isLoading &&
    !tags.isLoading &&
    performers.items.length + studios.items.length + tags.items.length === 0;

  return (
    <main className="px-4 py-6 sm:px-6 lg:px-8">
      <form
        role="search"
        onSubmit={(event) => event.preventDefault()}
        className="relative mx-auto max-w-3xl"
      >
        <MagnifyingGlassIcon
          aria-hidden="true"
          className="pointer-events-none absolute start-4 top-1/2 h-5 w-5 -translate-y-1/2 text-pearl-500"
        />
        <input
          type="search"
          value={text}
          onChange={(event) => setText(event.target.value)}
          autoFocus={!query}
          placeholder={t`Search ${sceneNoun.other}, performers, studios, tags`}
          aria-label={t`Search`}
          className="min-h-[52px] w-full rounded-full border border-noir-600 bg-noir-850 ps-12 pe-12 text-base text-pearl-100 placeholder:text-pearl-500 focus:border-crimson-400 focus:outline-none focus:ring-2 focus:ring-crimson-400/40"
        />
        {text && (
          <button
            type="button"
            onClick={() => setText('')}
            aria-label={t`Clear search`}
            className="absolute end-2 top-1/2 flex h-10 w-10 -translate-y-1/2 items-center justify-center rounded-full text-pearl-400 hover:bg-noir-800 hover:text-pearl-100"
          >
            <XMarkIcon aria-hidden="true" className="h-5 w-5" />
          </button>
        )}
      </form>
      <p className="mx-auto mt-2 max-w-3xl text-end text-xs">
        <Link
          to="/search"
          search={{ advanced: '1', ...(query ? { q: query } : {}) }}
          className="text-pearl-500 underline-offset-4 hover:text-pearl-300 hover:underline"
        >
          {t`Advanced catalog search`}
        </Link>
      </p>

      {!searching && (
        <p className="mt-16 text-center text-sm text-pearl-500">
          {t`Type at least two letters. Every word must match a title, performer, studio or tag.`}
        </p>
      )}
      {nothing && (
        <div className="mx-auto mt-12 max-w-md text-center">
          <MagnifyingGlassIcon aria-hidden="true" className="mx-auto h-8 w-8 text-pearl-600" />
          <p className="mt-3 text-sm text-pearl-400">{t`Nothing matches “${query}”.`}</p>
          <p className="mt-1 text-xs text-pearl-500">{t`Try fewer words, or part of a name.`}</p>
        </div>
      )}

      {searching && (
        <>
          <EntityRow
            title={t`Performers`}
            kind="performer"
            items={performers.items}
            total={performers.total}
          />
          <EntityRow title={t`Studios`} kind="studio" items={studios.items} total={studios.total} />
          {tags.items.length > 0 && (
            <section className="mt-6" aria-label={t`Tags`}>
              <h2 className="text-sm font-medium text-pearl-300">
                {t`Tags`} <span className="font-normal text-pearl-500">({tags.total})</span>
              </h2>
              <ul className="mt-3 flex flex-wrap gap-2">
                {tags.items.map((tag) => (
                  <li key={tag.id}>
                    <Link
                      to="/scenes"
                      search={{
                        tags: tag.id,
                        ...(library ? { library } : {}),
                      }}
                      className="inline-flex min-h-[36px] items-center gap-2 rounded-full border border-noir-600 px-3 text-sm text-pearl-200 hover:border-pearl-400 hover:text-white"
                    >
                      {tag.name}
                      <span className="text-xs text-pearl-500">{tag.sceneCount}</span>
                    </Link>
                  </li>
                ))}
              </ul>
            </section>
          )}

          <section className="mt-8" aria-label={sceneNoun.Other}>
            <h2 className="text-sm font-medium text-pearl-300">
              {sceneNoun.Other}{' '}
              {scenes.isSuccess && (
                <span className="font-normal text-pearl-500">({sceneTotal})</span>
              )}
            </h2>
            {scenes.isLoading && (
              <ul aria-hidden="true" className={`mt-4 ${gridClassName}`}>
                {Array.from({ length: 10 }, (_, index) => (
                  <li key={index}>
                    <ScenePlaceholderCard aspect={movies ? 'aspect-[2/3]' : 'aspect-video'} />
                  </li>
                ))}
              </ul>
            )}
            {scenes.isError && (
              <div role="alert" className="mt-4 text-sm text-crimson-300">
                {t`The search could not be finished.`}{' '}
                <button type="button" onClick={() => void scenes.refetch()} className="underline">
                  {t`Retry`}
                </button>
              </div>
            )}
            {scenes.isSuccess && sceneTotal > 0 && (
              <div className="mt-4">
                <WindowedSceneGrid
                  libraryId={libraryId}
                  options={asListOptions(options)}
                  queryKey={queryKey}
                  firstPage={scenes.data}
                  className={gridClassName}
                  renderScene={renderScene}
                  placeholder={
                    <ScenePlaceholderCard aspect={movies ? 'aspect-[2/3]' : 'aspect-video'} />
                  }
                  estimateRowHeight={movies ? 360 : 300}
                  label={sceneNoun.Other}
                  fallback={
                    <ul className={gridClassName}>
                      {(scenes.data?.items ?? []).map((scene, index) => (
                        <li key={scene.id}>{renderScene(scene, index)}</li>
                      ))}
                    </ul>
                  }
                />
              </div>
            )}
          </section>
        </>
      )}
    </main>
  );
};

export default SearchPage;
