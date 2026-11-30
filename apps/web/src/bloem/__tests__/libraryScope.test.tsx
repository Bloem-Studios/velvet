import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, renderHook, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { onlyInLibrary } from '../libraryScope';
import { reloadCurrentLibraryFromStorage, setCurrentLibraryId } from '../currentLibrary';
import { useHomepageFeed } from '../../modules/homepage/hooks/useHomepageFeed';
import Favorites from '../../app/pages/Favorites';
import { SessionAuthProvider } from '../../app/context/SessionAuthProvider';
import { SettingsProvider } from '../../app/context/SettingsProvider';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import type { ContinueWatchingProgress } from '../../platform/query/continueWatchingQueryOptions';

// Bloem: Continue watching and Favorites are account-wide in Core; each library shows only its
// own items, so library B's are hidden while library A is current.

const continueState = vi.hoisted(() => ({ progress: [] as unknown[] }));
const favoritesState = vi.hoisted(() => ({ scenes: [] as unknown[] }));

vi.mock('../../hooks/usePlaybackProgress', () => ({
  useContinueWatching: () => ({ scenes: continueState.progress, isLoading: false }),
}));
vi.mock('../../hooks/useFavorites', () => ({
  useFavorites: () => ({
    favorites: { scenes: favoritesState.scenes, performers: [], studios: [], tags: [] },
    isLoading: false,
  }),
}));
vi.mock('../../components/SceneCard', () => ({
  default: ({ scene }: { scene: { title: string } }) => (
    <div data-testid="scene-card">{scene.title}</div>
  ),
}));

const libraryA = 'library-a';
const libraryB = 'library-b';

const summary = (id: string, libraryId: string, title: string) => ({
  id,
  libraryId,
  title,
  description: '',
  performers: [],
  studios: [],
  tags: [],
  durationMs: 600_000,
  width: 1920,
  height: 1080,
  isVr: false,
  interactive: false,
  organized: false,
  createdAt: '2026-09-08T00:00:00Z',
  updatedAt: '2026-09-08T00:00:00Z',
  artworkState: 'missing',
  artworkUrl: '',
  previewState: 'missing',
  previewUrl: '',
});

const progress = (id: string, libraryId: string, title: string): ContinueWatchingProgress => ({
  sceneId: id,
  positionSeconds: 120,
  durationSeconds: 600,
  updatedAt: 10,
  completed: false,
  scene: summary(id, libraryId, title) as ContinueWatchingProgress['scene'],
});

const stubCore = () =>
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request | string | URL) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      const path = url.pathname;
      if (path === '/api/v1/libraries')
        return Response.json({
          items: [
            { id: libraryA, name: 'Scenes', createdAt: '', updatedAt: '' },
            { id: libraryB, name: 'Movies', createdAt: '', updatedAt: '' },
          ],
          nextCursor: null,
        });
      if (/^\/api\/v1\/libraries\/[^/]+\/scenes$/.test(path))
        return Response.json({ items: [], nextCursor: null, total: 0 });
      if (path.endsWith('/entities')) return Response.json({ items: [], nextCursor: null });
      return Response.json({ authenticated: false });
    })
  );

describe('onlyInLibrary', () => {
  it('keeps the library’s items and those whose library is unknown', () => {
    const items = [
      { id: '1', libraryId: libraryA },
      { id: '2', libraryId: libraryB },
      { id: '3' },
    ];
    expect(onlyInLibrary(items, libraryA).map(({ id }) => id)).toEqual(['1', '3']);
    expect(onlyInLibrary(items, libraryB).map(({ id }) => id)).toEqual(['2', '3']);
  });

  it('keeps everything until a library is resolved, and the same array when nothing is hidden', () => {
    const items = [{ id: '1', libraryId: libraryA }];
    expect(onlyInLibrary(items, '')).toBe(items);
    expect(onlyInLibrary(items, libraryA)).toBe(items);
  });

  it('reads the library through an accessor', () => {
    const items = [{ scene: { libraryId: libraryA } }, { scene: { libraryId: libraryB } }];
    expect(onlyInLibrary(items, libraryB, (item) => item.scene.libraryId)).toEqual([items[1]]);
  });
});

describe('Continue watching and Favorites follow the library switcher', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    reloadCurrentLibraryFromStorage();
    setCurrentLibraryId(libraryA);
    continueState.progress = [];
    favoritesState.scenes = [];
    stubCore();
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  });

  it('test_continue_watching_hides_other_library_items', async () => {
    continueState.progress = [
      progress('scene-a', libraryA, 'Scene in A'),
      progress('movie-b', libraryB, 'Movie in B'),
    ];
    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <QueryClientProvider client={client}>
        <SessionAuthProvider>
          <SettingsProvider>{children}</SettingsProvider>
        </SessionAuthProvider>
      </QueryClientProvider>
    );
    const { result } = renderHook(
      () =>
        useHomepageFeed({
          recommendationMode: 'local',
          history: [],
          contentCategory: 'all',
          vrFilter: 'all',
          watchedSceneVisibility: 'show',
        }),
      { wrapper }
    );

    await waitFor(() => expect(result.current.libraryId).toBe(libraryA));
    await waitFor(() =>
      expect(result.current.continueWatchingScenes.map(({ title }) => title)).toEqual([
        'Scene in A',
      ])
    );

    // The hero is the rail's first item, so it follows too.
    act(() => setCurrentLibraryId(libraryB));
    await waitFor(() =>
      expect(result.current.continueWatchingScenes.map(({ title }) => title)).toEqual([
        'Movie in B',
      ])
    );
  });

  it('test_favorites_hide_other_library_scenes', async () => {
    favoritesState.scenes = [
      { id: 'scene-a', libraryId: libraryA, title: 'Favorite in A', addedAt: 2 },
      { id: 'movie-b', libraryId: libraryB, title: 'Favorite in B', addedAt: 1 },
    ];
    render(
      <QueryClientProvider client={client}>
        <SessionAuthProvider>
          <SettingsProvider>
            <TanStackRouterTestProvider initialEntries={['/collection?tab=scenes']}>
              <Favorites />
            </TanStackRouterTestProvider>
          </SettingsProvider>
        </SessionAuthProvider>
      </QueryClientProvider>
    );

    await waitFor(() =>
      expect(screen.getAllByTestId('scene-card').map((card) => card.textContent)).toEqual([
        'Favorite in A',
      ])
    );
    act(() => setCurrentLibraryId(libraryB));
    await waitFor(() =>
      expect(screen.getAllByTestId('scene-card').map((card) => card.textContent)).toEqual([
        'Favorite in B',
      ])
    );
  });
  it('test_favorites_all_tab_and_counts_hide_other_library_scenes', async () => {
    favoritesState.scenes = [
      { id: 'scene-a', libraryId: libraryA, title: 'Favorite in A', addedAt: 2 },
      { id: 'movie-b', libraryId: libraryB, title: 'Favorite in B', addedAt: 1 },
    ];
    render(
      <QueryClientProvider client={client}>
        <SessionAuthProvider>
          <SettingsProvider>
            <TanStackRouterTestProvider initialEntries={['/collection']}>
              <Favorites />
            </TanStackRouterTestProvider>
          </SettingsProvider>
        </SessionAuthProvider>
      </QueryClientProvider>
    );

    await waitFor(() =>
      expect(screen.getAllByTestId('scene-card').map((card) => card.textContent)).toEqual([
        'Favorite in A',
      ])
    );
    expect(screen.getByText(/^1 items saved$/)).toBeInTheDocument();
    expect(screen.queryByText('Favorite in B')).not.toBeInTheDocument();
  });
});
