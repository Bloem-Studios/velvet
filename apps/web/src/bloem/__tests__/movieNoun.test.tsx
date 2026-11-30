import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, renderHook, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useSceneNoun } from '../movieNoun';
import { reloadCurrentLibraryFromStorage, setCurrentLibraryId } from '../currentLibrary';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import { queryKeys } from '../../platform/query/keys';
import type { SessionUser } from '../../platform/query/sessionAuthQueryOptions';
import { SettingsProvider } from '../../app/context/SettingsProvider';
import { SurfaceProvider } from '../../app/context/SurfaceProvider';
import CanonicalEntityDetail from '../../app/pages/CanonicalEntityDetail';
import Search from '../../app/pages/Search';
import SceneResultsList from '../../modules/search/components/SceneResultsList';
import SearchEmptyState from '../../modules/search/components/SearchEmptyState';
import RelatedSceneRecommendations from '../../components/RelatedSceneRecommendations';

vi.mock('../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

const searchVelvetCatalog = vi.fn();
vi.mock('../../platform/velvet/catalogDiscoverySdk', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  searchVelvetCatalog: (...args: unknown[]) => searchVelvetCatalog(...args),
}));

const MAIN = '00000000-0000-4000-8000-000000000001';
const MOVIES = '00000000-0000-4000-8000-000000000003';
const PERFORMER = '00000000-0000-4000-8000-000000000004';
const SCENE = '00000000-0000-4000-8000-000000000005';

const LIBRARIES = [
  { id: MAIN, name: 'Main' },
  { id: MOVIES, name: 'Films' },
];

const requestUrl = (input: RequestInfo | URL): URL =>
  new URL(input instanceof Request ? input.url : String(input), window.location.origin);

const timestamps = { createdAt: '2026-08-11T00:00:00Z', updatedAt: '2026-08-11T00:00:00Z' };

const clientPolicy = (libraryId: string) => ({
  version: 'v1',
  environment: 'production',
  revision: 1,
  expiresAt: new Date(Date.now() + 600_000).toISOString(),
  cacheTtlSeconds: 60,
  appliedScopes: [`library:${libraryId}`],
  rules: {
    imagesAllowed: true,
    galleriesAllowed: false,
    originalMediaAllowed: true,
    downloadsAllowed: true,
    maxDownloadBytes: 1_000_000,
    immersivePlaybackAllowed: true,
    offlineStorageAllowed: false,
    castingAllowed: false,
    externalPlaybackAllowed: false,
    passthroughAllowed: false,
    mixedRealityAllowed: false,
    spatialSensingAllowed: false,
    interactiveDevicesAllowed: false,
    maxDownloadItems: 1,
    downloadRetentionHours: 1,
    maxPlaybackWidth: 7680,
    maxPlaybackHeight: 4320,
    maxPlaybackBitrate: 100_000_000,
    allowedRenditionClasses: ['stream'],
  },
});

const mockFetch = (movieLibraryIds: string[] = [MOVIES]) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = requestUrl(input);
    if (url.pathname === '/api/bloem/config') return Response.json({ movieLibraryIds });
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({
        items: LIBRARIES.map((library) => ({ ...library, ...timestamps })),
        nextCursor: null,
      });
    }
    if (url.pathname === `/api/v1/entities/${PERFORMER}`) {
      return Response.json({
        entity: {
          id: PERFORMER,
          libraryId: MOVIES,
          kind: 'performer',
          name: 'Film performer',
          description: '',
          parentId: null,
          sceneCount: 0,
          artworkState: 'missing',
          artworkUrl: '',
          ...timestamps,
        },
        parent: null,
        children: [],
        scenes: [],
        markers: [],
        childCount: 0,
        sceneCount: 0,
        markerCount: 0,
        externalAliases: [],
        metadataClaims: [],
      });
    }
    if (url.pathname.startsWith(`/api/v1/libraries/${MOVIES}/scenes`)) {
      return Response.json({ items: [], total: 0, nextCursor: null });
    }
    if (url.pathname.startsWith('/api/v1/client-policy')) {
      return Response.json(clientPolicy(url.searchParams.get('libraryId') ?? MOVIES));
    }
    if (url.pathname.endsWith('/related')) return Response.json({ items: [], nextCursor: null });
    return new Response(null, { status: 404 });
  });

const VIEWER: SessionUser = { id: 'viewer', email: 'viewer@example.test', name: 'Viewer' };

// A signed-in session, as SessionAuthProvider leaves it in the cache; `null` is signed out.
const newClient = (session: SessionUser | null = VIEWER) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(queryKeys.session(), session);
  return client;
};

const renderWithProviders = (node: React.ReactNode, entry = '/') =>
  render(
    <QueryClientProvider client={newClient()}>
      <I18nProvider i18n={i18n}>
        <SettingsProvider>
          <SurfaceProvider>
            <TanStackRouterTestProvider initialEntries={[entry]}>{node}</TanStackRouterTestProvider>
          </SurfaceProvider>
        </SettingsProvider>
      </I18nProvider>
    </QueryClientProvider>
  );

describe('movie wording in a movie library', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    searchVelvetCatalog.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  const hookWrapper = (client: QueryClient) =>
    function Wrapper({ children }: { children: React.ReactNode }) {
      return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    };

  it('test_noun_movies_in_movie_library', async () => {
    mockFetch();
    setCurrentLibraryId(MOVIES);
    const { result } = renderHook(() => useSceneNoun(), { wrapper: hookWrapper(newClient()) });
    await waitFor(() => expect(result.current.isMovies).toBe(true));
    expect(result.current).toEqual({
      isMovies: true,
      one: 'movie',
      other: 'movies',
      One: 'Movie',
      Other: 'Movies',
    });

    // A library named by the caller (the entity's or the route's) wins over the current one.
    const namedClient = newClient();
    const named = renderHook(() => useSceneNoun(MAIN), { wrapper: hookWrapper(namedClient) });
    await waitFor(() =>
      expect(namedClient.getQueryState(['bloem', 'config'])?.status).toBe('success')
    );
    expect(named.result.current.isMovies).toBe(false);
    expect(named.result.current.Other).toBe('Scenes');
  });

  it('test_noun_scenes_elsewhere_and_without_query_client', async () => {
    const fetchMock = mockFetch();
    setCurrentLibraryId(MAIN);
    const { result } = renderHook(() => useSceneNoun(), { wrapper: hookWrapper(newClient()) });
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([input]) => requestUrl(input).pathname === '/api/bloem/config')
      ).toBe(true)
    );
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(result.current).toEqual({
      isMovies: false,
      one: 'scene',
      other: 'scenes',
      One: 'Scene',
      Other: 'Scenes',
    });

    // No QueryClientProvider (upstream's shell tests): upstream wording, no throw, no request.
    fetchMock.mockClear();
    setCurrentLibraryId(MOVIES);
    const bare = renderHook(() => useSceneNoun());
    expect(bare.result.current.isMovies).toBe(false);
    expect(bare.result.current.Other).toBe('Scenes');
    expect(fetchMock).not.toHaveBeenCalled();

    // Signed out: nothing to read (the gateway would refuse), so upstream wording, no request.
    const signedOut = renderHook(() => useSceneNoun(), {
      wrapper: hookWrapper(newClient(null)),
    });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(signedOut.result.current.Other).toBe('Scenes');
    expect(fetchMock).not.toHaveBeenCalled();

    // A failed config read is not retried by the next surface to mount.
    fetchMock.mockImplementation(async () => new Response(null, { status: 502 }));
    const failing = newClient();
    renderHook(() => useSceneNoun(), { wrapper: hookWrapper(failing) });
    await waitFor(() => expect(failing.getQueryState(['bloem', 'config'])?.status).toBe('error'));
    const configReads = () =>
      fetchMock.mock.calls.filter(([input]) => requestUrl(input).pathname === '/api/bloem/config')
        .length;
    expect(configReads()).toBe(1);
    const second = renderHook(() => useSceneNoun(), { wrapper: hookWrapper(failing) });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(configReads()).toBe(1);
    expect(failing.getQueryState(['bloem', 'config'])?.status).toBe('error');
    expect(second.result.current.Other).toBe('Scenes');
  });

  it('test_noun_follows_library_switch', async () => {
    mockFetch();
    setCurrentLibraryId(MOVIES);
    const client = newClient();
    const { result } = renderHook(() => useSceneNoun(), { wrapper: hookWrapper(client) });
    await waitFor(() => expect(result.current.Other).toBe('Movies'));

    act(() => setCurrentLibraryId(MAIN));
    expect(result.current.isMovies).toBe(false);
    expect(result.current.Other).toBe('Scenes');
    expect(result.current.one).toBe('scene');

    act(() => setCurrentLibraryId(MOVIES));
    expect(result.current.Other).toBe('Movies');
    cleanup();

    // On a surface: the search dropdown's header follows the switch both ways, no stale noun.
    renderWithProviders(
      <SceneResultsList
        scenes={[{ id: SCENE, title: 'Feature film' }]}
        selectedIndex={null}
        baseIndex={0}
        onMouseEnter={() => {}}
        onSelect={() => {}}
      />
    );
    expect(await screen.findByRole('heading', { name: 'Movies' })).toBeInTheDocument();
    act(() => setCurrentLibraryId(MAIN));
    expect(screen.getByRole('heading', { name: 'Scenes' })).toBeInTheDocument();
    expect(screen.queryByText('Movies')).toBeNull();
    act(() => setCurrentLibraryId(MOVIES));
    expect(screen.getByRole('heading', { name: 'Movies' })).toBeInTheDocument();
  });

  it('test_performer_page_says_movies_in_movie_library', async () => {
    mockFetch();
    renderWithProviders(<CanonicalEntityDetail kind="performer" />, `/performer/${PERFORMER}`);

    expect(await screen.findByRole('heading', { name: 'Film performer', level: 1 })).toBeVisible();
    expect(await screen.findByText('No related movies are available.')).toBeInTheDocument();
    expect(screen.getByText('0 movies')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: /^Movies/ })).toBeInTheDocument();
    expect(screen.queryByText(/scenes?\b/i)).toBeNull();
  });

  it('test_search_tabs_and_dropdown_say_movies', async () => {
    mockFetch();
    setCurrentLibraryId(MOVIES);
    searchVelvetCatalog.mockResolvedValue({
      items: [
        {
          kind: 'scene',
          id: SCENE,
          title: 'Feature film',
          subtitle: '',
          ...timestamps,
          target: { type: 'detail', entityKind: 'scene', entityId: SCENE },
        },
      ],
      counts: { scene: 1, performer: 0, studio: 0, tag: 0 },
      nextCursor: null,
    });
    renderWithProviders(<Search />, '/search?q=Feature');

    expect(await screen.findByRole('link', { name: /Feature film/ })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('button', { name: /^Movies/ })).toBeTruthy());
    expect(screen.queryByRole('button', { name: /^Scenes/ })).toBeNull();
    cleanup();

    // The search overlay's dropdown: the scene section header and the empty-state sentence
    // (shown when there are no trending tags).
    searchVelvetCatalog.mockResolvedValue({ items: [], counts: {}, nextCursor: null });
    renderWithProviders(
      <>
        <SceneResultsList
          scenes={[{ id: SCENE, title: 'Feature film' }]}
          selectedIndex={null}
          baseIndex={0}
          onMouseEnter={() => {}}
          onSelect={() => {}}
        />
        <SearchEmptyState
          recentSearches={[]}
          onSelectRecent={() => {}}
          onRemoveRecent={() => {}}
          onClearRecent={() => {}}
        />
      </>
    );
    expect(await screen.findByText('Movies')).toBeInTheDocument();
    expect(
      screen.getByText('Search for movies, performers, studios, or tags to get started.')
    ).toBeInTheDocument();
  });

  it('test_related_rail_says_related_movies', async () => {
    mockFetch();
    setCurrentLibraryId(MAIN);
    renderWithProviders(
      <RelatedSceneRecommendations libraryId={MOVIES} sceneId={SCENE} imagesAllowed />
    );
    expect(await screen.findByRole('heading', { name: 'Related movies' })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'Related movies' })).toBeInTheDocument();
    cleanup();

    // The scene's own library decides, not the current one.
    renderWithProviders(
      <RelatedSceneRecommendations libraryId={MAIN} sceneId={SCENE} imagesAllowed />
    );
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.getByRole('heading', { name: 'Related scenes' })).toBeInTheDocument();
  });
});
