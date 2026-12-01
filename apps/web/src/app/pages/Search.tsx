import React, { useEffect, useMemo, useState } from 'react';
import { MagnifyingGlassIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';

import { useSessionAuth } from '../context/SessionAuthProvider';
import { useSceneNoun } from '../../bloem/movieNoun';
import { hasAdminAccess } from '../../platform/admin/access';
import type {
  CatalogDiscoveryRequest,
  DiscoveryKind,
} from '../../platform/velvet/catalogDiscoverySdk';
import {
  loadCatalogSavedViews,
  saveCatalogSavedViews,
  upsertCatalogSavedView,
  type CatalogSavedView,
} from '../../modules/search/localSavedViews';
import { catalogTargetHref } from '../../modules/search/catalogTargetNavigation';
import AlsoKnownAs from '../../components/AlsoKnownAs';
import { startJourney } from '../../platform/performance/journeys';
import { useAppReadyWhen, useCompleteJourneyWhen } from '../../platform/performance/useJourney';
import {
  catalogDiscoveryQuery,
  catalogStatisticsQuery,
  parseCatalogSearchRouteSearch,
  useCatalogBrowseRoute,
} from '../../modules/browse/catalogBrowseRouteState';
import { ContinuousScroll } from '../../bloem/scroll/ContinuousScroll';

const publicKinds: DiscoveryKind[] = [
  'scene',
  'image',
  'gallery',
  'performer',
  'studio',
  'tag',
  'group',
  'marker',
];
const physicalKinds: DiscoveryKind[] = ['file', 'folder'];

const kindLabel = (kind: DiscoveryKind): string => {
  const labels: Record<DiscoveryKind, string> = {
    scene: t`Scenes`,
    image: t`Images`,
    gallery: t`Galleries`,
    performer: t`Performers`,
    studio: t`Studios`,
    tag: t`Tags`,
    group: t`Groups`,
    marker: t`Markers`,
    file: t`Files`,
    folder: t`Folders`,
  };
  return labels[kind];
};

const Search: React.FC = () => {
  const route = useCatalogBrowseRoute(parseCatalogSearchRouteSearch);
  const { libraryId, libraries, setSearch } = route;
  const sceneNoun = useSceneNoun(libraryId); // Bloem: "Movies" in a movie library
  const { user } = useSessionAuth();
  const isAdmin = hasAdminAccess(user);
  const availableKinds = useMemo(
    () => (isAdmin ? [...publicKinds, ...physicalKinds] : publicKinds),
    [isAdmin]
  );
  const { query, targetId, tab: requestedKind } = route.search;
  const activeKind = availableKinds.includes(requestedKind as DiscoveryKind)
    ? (requestedKind as DiscoveryKind)
    : null;
  const [savedViews, setSavedViews] = useState<CatalogSavedView[]>(() => loadCatalogSavedViews());
  const [viewName, setViewName] = useState('');
  const [queryInput, setQueryInput] = useState(query);
  const [savedViewError, setSavedViewError] = useState(false);
  const [queryMode, setQueryMode] = useState<CatalogDiscoveryRequest['queryMode']>('contains');
  const [description, setDescription] = useState<CatalogDiscoveryRequest['description']>('any');
  const [sort, setSort] = useState<CatalogDiscoveryRequest['sort']>('name');
  const [direction, setDirection] = useState<CatalogDiscoveryRequest['direction']>('asc');
  const kinds = useMemo(
    () => (activeKind ? [activeKind] : availableKinds),
    [activeKind, availableKinds]
  );
  const request = useMemo<CatalogDiscoveryRequest>(
    () => ({
      query,
      targetId,
      queryMode,
      description,
      kinds,
      sort,
      direction,
    }),
    [query, targetId, queryMode, description, kinds, sort, direction]
  );
  const results = useInfiniteQuery(catalogDiscoveryQuery(libraryId, request));
  const statistics = useQuery({
    ...catalogStatisticsQuery(libraryId),
    enabled: Boolean(libraryId && isAdmin),
  });
  const items = results.data?.pages.flatMap((page) => page.items) ?? [];
  const counts = results.data?.pages[0]?.counts ?? {};
  const total = Object.values(counts).reduce((sum, count) => sum + (count ?? 0), 0);
  const resultsRendered = results.isSuccess && !results.isFetching;
  useCompleteJourneyWhen('search_results', resultsRendered, results.data);
  useAppReadyWhen(resultsRendered);

  useEffect(() => {
    const defaultView = savedViews.find((view) => view.libraryId === libraryId && view.isDefault);
    if (!defaultView || query || activeKind) return;
    setQueryMode(defaultView.query.queryMode ?? 'contains');
    setDescription(defaultView.query.description ?? 'any');
    setSort(defaultView.query.sort ?? 'name');
    setDirection(defaultView.query.direction ?? 'asc');
    const defaultKind =
      defaultView.query.kinds?.length === 1 && availableKinds.includes(defaultView.query.kinds[0])
        ? defaultView.query.kinds[0]
        : null;
    setSearch({
      q: defaultView.query.query || undefined,
      tab: defaultKind ?? undefined,
      targetId: defaultView.query.targetId || undefined,
      library: libraryId || undefined,
    });
  }, [activeKind, availableKinds, libraryId, setSearch, query, savedViews]);

  useEffect(() => setQueryInput(query), [query]);

  const setRouteSearch = (
    nextQuery: string,
    nextKind: DiscoveryKind | null = activeKind,
    nextTargetId = ''
  ) =>
    setSearch({
      q: nextQuery.trim() || undefined,
      tab: nextKind ?? undefined,
      targetId: nextTargetId || undefined,
      library: libraryId || undefined,
    });

  const saveView = () => {
    const name = viewName.trim();
    if (!name || !libraryId) return;
    const next = upsertCatalogSavedView(savedViews, {
      id: crypto.randomUUID(),
      name,
      libraryId,
      isDefault: false,
      query: request,
    });
    if (!saveCatalogSavedViews(next)) {
      setSavedViewError(true);
      return;
    }
    setSavedViewError(false);
    setSavedViews(next);
    setViewName('');
  };

  const applyView = (view: CatalogSavedView) => {
    setQueryMode(view.query.queryMode ?? 'contains');
    setDescription(view.query.description ?? 'any');
    setSort(view.query.sort ?? 'name');
    setDirection(view.query.direction ?? 'asc');
    const nextKind =
      view.query.kinds?.length === 1 && availableKinds.includes(view.query.kinds[0])
        ? view.query.kinds[0]
        : null;
    setRouteSearch(view.query.query ?? '', nextKind ?? null, view.query.targetId ?? '');
  };

  const makeDefault = (selected: CatalogSavedView) => {
    const next = savedViews.map((view) => ({
      ...view,
      isDefault: view.libraryId === selected.libraryId ? view.id === selected.id : view.isDefault,
    }));
    if (!saveCatalogSavedViews(next)) {
      setSavedViewError(true);
      return;
    }
    setSavedViewError(false);
    setSavedViews(next);
  };

  const removeView = (id: string) => {
    const next = savedViews.filter((view) => view.id !== id);
    if (!saveCatalogSavedViews(next)) {
      setSavedViewError(true);
      return;
    }
    setSavedViewError(false);
    setSavedViews(next);
  };

  if (route.isLoading) {
    return (
      <div
        role="status"
        className="px-4 py-12 text-center text-sm text-pearl-500"
      >{t`Loading libraries…`}</div>
    );
  }
  if (route.isError) {
    return (
      <div role="alert" className="px-4 py-12 text-center text-sm text-crimson-300">
        {t`We couldn’t load the available libraries. Try again.`}
      </div>
    );
  }

  return (
    <main className="mx-auto min-h-full max-w-7xl px-4 py-6 sm:px-6 lg:px-8">
      <header className="border-b border-noir-700 pb-5">
        <div className="flex flex-col gap-4 lg:flex-row lg:items-end lg:justify-between">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-pearl-50">{t`Search`}</h1>
            <p className="mt-1 text-sm text-pearl-500">{t`Search the complete canonical catalog without exposing storage paths.`}</p>
          </div>
          <label className="text-sm text-pearl-400">
            {t`Library`}
            <select
              value={libraryId}
              onChange={(event) => route.selectLibrary(event.target.value)}
              className="ms-3 min-h-[44px] rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
            >
              {libraries.map((library) => (
                <option key={library.id} value={library.id}>
                  {library.name}
                </option>
              ))}
            </select>
          </label>
        </div>
        <form
          className="mt-5 flex gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            const form = new FormData(event.currentTarget);
            startJourney('search_results');
            setRouteSearch(String(form.get('query') ?? ''));
          }}
        >
          <label className="sr-only" htmlFor="catalog-search">{t`Search catalog`}</label>
          <input
            id="catalog-search"
            name="query"
            value={queryInput}
            onChange={(event) => setQueryInput(event.target.value)}
            placeholder={t`Title, description, identity, or path`}
            className="min-h-[44px] min-w-0 flex-1 rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100 placeholder:text-pearl-500"
          />
          <button
            type="submit"
            className="min-h-[44px] rounded-md bg-crimson-600 px-5 text-sm font-medium text-white hover:bg-crimson-500"
          >
            {t`Search`}
          </button>
        </form>
      </header>

      <section
        aria-label={t`Search filters`}
        className="mt-5 grid gap-3 sm:grid-cols-2 lg:grid-cols-4"
      >
        <label className="text-sm text-pearl-400">
          {t`Match`}
          <select
            value={queryMode}
            onChange={(event) => setQueryMode(event.target.value as typeof queryMode)}
            className="mt-1 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
          >
            <option value="contains">{t`Contains`}</option>
            <option value="prefix">{t`Starts with`}</option>
            <option value="equals">{t`Exact`}</option>
          </select>
        </label>
        <label className="text-sm text-pearl-400">
          {t`Description`}
          <select
            value={description}
            onChange={(event) => setDescription(event.target.value as typeof description)}
            className="mt-1 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
          >
            <option value="any">{t`Any`}</option>
            <option value="present">{t`Present`}</option>
            <option value="missing">{t`Missing`}</option>
          </select>
        </label>
        <label className="text-sm text-pearl-400">
          {t`Sort`}
          <select
            value={sort}
            onChange={(event) => setSort(event.target.value as typeof sort)}
            className="mt-1 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
          >
            <option value="name">{t`Name`}</option>
            <option value="created_at">{t`Created`}</option>
            <option value="updated_at">{t`Updated`}</option>
          </select>
        </label>
        <label className="text-sm text-pearl-400">
          {t`Direction`}
          <select
            value={direction}
            onChange={(event) => setDirection(event.target.value as typeof direction)}
            className="mt-1 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
          >
            <option value="asc">{t`Ascending`}</option>
            <option value="desc">{t`Descending`}</option>
          </select>
        </label>
      </section>

      <nav
        aria-label={t`Result type`}
        className="mt-5 flex flex-wrap gap-1 border-b border-noir-700 pb-2"
      >
        <button
          type="button"
          onClick={() => setRouteSearch(query, null)}
          aria-pressed={!activeKind}
          className={`min-h-[40px] rounded-md px-3 text-sm ${!activeKind ? 'bg-crimson-600 text-white' : 'text-pearl-400 hover:bg-noir-800'}`}
        >
          {t`All`} <span aria-hidden="true">{total}</span>
        </button>
        {availableKinds.map((kind) => (
          <button
            key={kind}
            type="button"
            onClick={() => setRouteSearch(query, kind)}
            aria-pressed={activeKind === kind}
            className={`min-h-[40px] rounded-md px-3 text-sm ${activeKind === kind ? 'bg-crimson-600 text-white' : 'text-pearl-400 hover:bg-noir-800'}`}
          >
            {kind === 'scene' ? sceneNoun.Other : kindLabel(kind)}{' '}
            <span aria-hidden="true">{counts[kind] ?? 0}</span>
          </button>
        ))}
      </nav>

      <section aria-label={t`Saved views`} className="mt-5 flex flex-wrap items-end gap-2">
        <label className="text-sm text-pearl-400">
          {t`View name`}
          <input
            value={viewName}
            onChange={(event) => setViewName(event.target.value)}
            maxLength={120}
            className="mt-1 block min-h-[44px] rounded-md border border-noir-600 bg-noir-850 px-3 text-pearl-100"
          />
        </label>
        <button
          type="button"
          onClick={saveView}
          disabled={!viewName.trim()}
          className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 disabled:opacity-50"
        >{t`Save locally`}</button>
        {savedViews
          .filter((view) => view.libraryId === libraryId)
          .map((view) => (
            <span
              key={view.id}
              className="inline-flex min-h-[44px] overflow-hidden rounded-md border border-noir-700"
            >
              <button
                type="button"
                onClick={() => applyView(view)}
                className="px-3 text-sm text-pearl-300 hover:bg-noir-800"
              >
                {view.name}
                {view.isDefault ? t` (default)` : ''}
              </button>
              <button
                type="button"
                onClick={() => makeDefault(view)}
                aria-label={t`Make ${view.name} the default view`}
                className="border-s border-noir-700 px-2 text-xs text-pearl-500 hover:bg-noir-800"
              >{t`Default`}</button>
              <button
                type="button"
                onClick={() => removeView(view.id)}
                aria-label={t`Remove ${view.name}`}
                className="border-s border-noir-700 px-2 text-xs text-pearl-500 hover:bg-noir-800"
              >
                ×
              </button>
            </span>
          ))}
      </section>

      {savedViewError && (
        <p role="alert" className="mt-2 text-sm text-crimson-300">
          {t`This view could not be saved in this browser.`}
        </p>
      )}

      {isAdmin && statistics.data && (
        <aside className="mt-5 border-y border-noir-700 py-3 text-xs text-pearl-500">
          {sceneNoun.isMovies
            ? t`${statistics.data.scenes} movies · ${statistics.data.editions} editions · ${statistics.data.renditions} renditions · ${statistics.data.blobs} unique blobs · ${statistics.data.availableLocations} available locations`
            : t`${statistics.data.scenes} scenes · ${statistics.data.editions} editions · ${statistics.data.renditions} renditions · ${statistics.data.blobs} unique blobs · ${statistics.data.availableLocations} available locations`}
        </aside>
      )}
      {isAdmin && statistics.isError && (
        <p role="alert" className="mt-5 text-sm text-crimson-300">
          {t`Catalog statistics are temporarily unavailable.`}
        </p>
      )}

      {results.isLoading && (
        <div
          role="status"
          className="py-12 text-center text-sm text-pearl-500"
        >{t`Searching catalog…`}</div>
      )}
      {results.isError && (
        <div
          role="alert"
          className="py-12 text-center text-sm text-crimson-300"
        >{t`We couldn’t finish the search. Try again.`}</div>
      )}
      {!results.isLoading && !results.isError && items.length === 0 && (
        <div className="mt-8 rounded-lg border border-noir-700 bg-noir-850 p-8 text-center">
          <MagnifyingGlassIcon className="mx-auto h-6 w-6 text-pearl-600" />
          <p className="mt-3 text-sm text-pearl-400">{t`No catalog items match this view.`}</p>
        </div>
      )}

      <ul className="mt-6 divide-y divide-noir-800 border-y border-noir-700">
        {items.map((item) => {
          const href = catalogTargetHref(item.target, libraryId);
          const body = (
            <>
              <div className="min-w-0">
                <p className="truncate text-sm font-medium text-pearl-100">{item.title}</p>
                <AlsoKnownAs alias={item.matchedAlias} />
                {item.subtitle && (
                  <p className="mt-1 truncate text-xs text-pearl-500">{item.subtitle}</p>
                )}
              </div>
              <span className="text-xs uppercase tracking-wide text-pearl-500">
                {item.kind === 'scene' ? sceneNoun.Other : kindLabel(item.kind)}
              </span>
            </>
          );
          return (
            <li key={`${item.kind}:${item.id}`}>
              <Link
                to={href}
                className="flex min-h-[64px] items-center justify-between gap-4 px-2 py-3 hover:bg-noir-850"
              >
                {body}
              </Link>
            </li>
          );
        })}
      </ul>
      {results.hasNextPage && (
        <div className="mt-6 flex justify-center">
          <button
            type="button"
            onClick={() => results.fetchNextPage()}
            disabled={results.isFetchingNextPage}
            className="min-h-[44px] rounded-md border border-noir-600 px-5 text-sm text-pearl-200 hover:bg-noir-800 disabled:opacity-50"
          >
            {results.isFetchingNextPage ? t`Loading…` : t`Load more`}
          </button>
        </div>
      )}
      <ContinuousScroll pager={results} />
    </main>
  );
};

export default Search;
