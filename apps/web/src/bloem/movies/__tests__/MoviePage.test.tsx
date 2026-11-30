import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Link, Outlet, useRouterState } from '@tanstack/react-router';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { SurfaceProvider } from '../../../app/context/SurfaceProvider';
import { SettingsProvider } from '../../../app/context/SettingsProvider';
import { FavoritesProvider } from '../../../app/context/FavoritesProvider';
import { queryClient as appQueryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { LIBRARY_ID, SCENE_ID, createFixtureNetwork } from '../../../perf/fixtureNetwork';
import { reloadCurrentLibraryFromStorage } from '../../currentLibrary';
import BloemSceneRoute from '../../BloemSceneRoute';
import { useRecordBackOrigins } from '../../../platform/router/backOrigin';
import { resetBackOriginsForTest } from '../../../platform/router/backOriginTitles';

const session = vi.hoisted(() => ({ user: { id: 'viewer', roles: ['user'] } as object }));
const mini = vi.hoisted(() => ({ session: undefined as Record<string, unknown> | undefined }));
const player = vi.hoisted(() => ({ props: undefined as Record<string, unknown> | undefined }));

vi.mock('../../../app/context/PersistentMiniPlayerProvider', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('../../../app/context/PersistentMiniPlayerProvider')>();
  return {
    ...actual,
    usePersistentMiniPlayer: () => ({ ...actual.usePersistentMiniPlayer(), session: mini.session }),
  };
});

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: session.user, isLoading: false, isAuthenticated: true }),
}));

vi.mock('../../../components/CanonicalPlaybackPlayer', () => ({
  default: (props: { renditionId: string; title: string }) => {
    player.props = props as unknown as Record<string, unknown>;
    return <div data-testid="scene-player">{`${props.renditionId} ${props.title}`}</div>;
  },
}));

const otherLibraryId = '00000000-0000-4000-8000-000000000002';

class InertIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

interface Setup {
  movieLibraries?: string[];
  configStatus?: number;
  scene?: Record<string, unknown>;
  backdrop?: { status: 'ready' | 'missing'; url: string } | null;
  performers?: unknown[];
  studios?: unknown[];
}

const entity = (kind: string, id: string, name: string) => ({
  id,
  libraryId: LIBRARY_ID,
  kind,
  name,
  description: '',
  sceneCount: 1,
  artworkState: 'missing',
  artworkUrl: '',
  parentId: null,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
});

const mockFetch = ({
  movieLibraries = [LIBRARY_ID],
  configStatus = 200,
  scene = {},
  backdrop = null,
  performers = [],
  studios = [],
}: Setup = {}) => {
  const network = createFixtureNetwork();
  return vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = new URL(
      input instanceof Request ? input.url : String(input),
      window.location.origin
    );
    if (url.pathname === '/api/bloem/config') {
      return configStatus === 200
        ? Response.json({ movieLibraryIds: movieLibraries })
        : new Response(null, { status: configStatus });
    }
    if (url.pathname === `/api/v1/scenes/${SCENE_ID}`) {
      const base = (await (await network.fetch(input, init)).json()) as Record<string, unknown>;
      return Response.json({ ...base, ...scene });
    }
    if (url.pathname === `/api/v1/scenes/${SCENE_ID}/relationships/performer`) {
      return Response.json({ items: performers });
    }
    if (url.pathname === `/api/v1/scenes/${SCENE_ID}/relationships/studio`) {
      return Response.json({ items: studios });
    }
    if (url.pathname === `/api/v1/libraries/${LIBRARY_ID}/artwork/scene/${SCENE_ID}/backdrop`) {
      if (!backdrop) return new Response(null, { status: 404 });
      return Response.json({
        libraryId: LIBRARY_ID,
        targetKind: 'scene',
        targetId: SCENE_ID,
        role: 'backdrop',
        assetId: 'asset-1',
        recipeVersion: '1',
        ...backdrop,
      });
    }
    return network.fetch(input, init);
  });
};

const renderRoute = () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <SettingsProvider>
        <SurfaceProvider>
          <FavoritesProvider>
            <TanStackRouterTestProvider initialEntries={[`/scene/${SCENE_ID}`]}>
              <BloemSceneRoute />
            </TanStackRouterTestProvider>
          </FavoritesProvider>
        </SurfaceProvider>
      </SettingsProvider>
    </QueryClientProvider>
  );
};

const movie = {
  title: 'Die Hard',
  description: 'A New York cop fights terrorists in a skyscraper.',
  releaseDate: '1988-12-23',
  director: 'John McTiernan',
  artworkState: 'ready',
  artworkUrl: '/api/v1/artwork/die-hard.jpg',
};

describe('MoviePage', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    session.user = { id: 'viewer', roles: ['user'] };
    mini.session = undefined;
    player.props = undefined;
    resetBackOriginsForTest();
    vi.stubGlobal('IntersectionObserver', InertIntersectionObserver);
    appQueryClient.clear();
    appQueryClient.setQueryData(queryKeys.session(), null);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('test_movie_page_shows_backdrop_title_year_runtime_plot_cast_play', async () => {
    mockFetch({
      scene: movie,
      backdrop: { status: 'ready', url: '/api/v1/artwork/die-hard-backdrop.jpg' },
      performers: [entity('performer', '00000000-0000-4000-8000-000000002001', 'Bruce Willis')],
      studios: [entity('studio', '00000000-0000-4000-8000-000000003001', '20th Century Fox')],
    });
    const { container } = renderRoute();

    expect(await screen.findByRole('heading', { name: 'Die Hard' })).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByTestId('movie-backdrop')).toHaveAttribute(
        'src',
        '/api/v1/artwork/die-hard-backdrop.jpg'
      )
    );
    expect(screen.getByText('1988')).toBeInTheDocument();
    // The fixture rendition runs 10 minutes.
    expect(screen.getByText('10m')).toBeInTheDocument();
    expect(screen.getByText(/skyscraper/)).toBeInTheDocument();
    expect(screen.getByText('John McTiernan')).toBeInTheDocument();
    expect(await screen.findByRole('link', { name: 'Bruce Willis' })).toHaveAttribute(
      'href',
      '/performer/00000000-0000-4000-8000-000000002001'
    );
    expect(await screen.findByRole('link', { name: '20th Century Fox' })).toBeInTheDocument();
    expect(screen.getByRole('img', { name: /Die Hard poster/ })).toHaveAttribute(
      'src',
      '/api/v1/artwork/die-hard.jpg'
    );
    expect(screen.getByRole('button', { name: 'Play' })).toBeEnabled();
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
    expect(container.textContent).not.toMatch(/undefined|NaN|1970/);
  });

  it('test_tmdb_link_from_external_alias', async () => {
    mockFetch({
      scene: { ...movie, externalAliases: [{ namespace: 'tmdb', externalId: '264467' }] },
    });
    renderRoute();
    const link = await screen.findByRole('link', { name: 'TMDB' });
    expect(link).toHaveAttribute('href', 'https://www.themoviedb.org/movie/264467');
  });

  it('shows no TMDB link without a tmdb alias', async () => {
    mockFetch({ scene: { ...movie, externalAliases: [{ namespace: 'stash', externalId: '7' }] } });
    renderRoute();
    await screen.findByRole('heading', { name: 'Die Hard' });
    expect(screen.queryByRole('link', { name: 'TMDB' })).toBeNull();
  });

  it('test_missing_backdrop_uses_blurred_cover', async () => {
    mockFetch({ scene: movie, backdrop: null });
    renderRoute();
    const hero = await screen.findByTestId('movie-backdrop-blurred-cover');
    await waitFor(() => expect(hero).toHaveAttribute('src', '/api/v1/artwork/die-hard.jpg'));
    expect(hero.className).toContain('blur');
    expect(screen.queryByTestId('movie-backdrop')).toBeNull();
  });

  it('test_missing_plot_and_director_hidden_cleanly', async () => {
    mockFetch({
      scene: {
        title: 'Untitled Film',
        description: '',
        releaseDate: null,
        director: undefined,
        artworkState: 'missing',
        artworkUrl: '',
      },
      backdrop: null,
    });
    const { container } = renderRoute();
    await screen.findByRole('heading', { name: 'Untitled Film' });
    expect(screen.getByTestId('movie-poster-placeholder')).toBeInTheDocument();
    expect(screen.queryByTestId('movie-backdrop')).toBeNull();
    expect(screen.queryByTestId('movie-backdrop-blurred-cover')).toBeNull();
    expect(screen.queryByText('Director')).toBeNull();
    expect(container.textContent).not.toMatch(/undefined|NaN|1970|null/);
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
  });

  it('test_file_details_from_renditions', async () => {
    mockFetch({ scene: movie });
    renderRoute();
    const details = await screen.findByRole('region', { name: 'File details' });
    const text = details.textContent ?? '';
    expect(text).toContain('1920×1080');
    expect(text).toContain('H264');
    expect(text).toContain('AAC');
    // The probe's demuxer list ("mov,mp4,m4a,3gp,3g2,mj2") shows as its familiar name.
    expect(within(details).getByText('Container').nextSibling?.textContent).toBe('MP4');
    expect(text).not.toContain('mov,mp4');
    expect(within(details).getByText('Size').nextSibling?.textContent).toBe('42 B');
  });

  it('test_play_starts_upstream_player', async () => {
    mockFetch({ scene: movie });
    renderRoute();
    fireEvent.click(await screen.findByRole('button', { name: 'Play' }));
    const player = await screen.findByTestId('scene-player');
    expect(player.textContent).toContain('rendition-1');
    expect(player.textContent).toContain('Die Hard');
  });

  it('test_poster_overlaps_only_the_hero_not_the_player', async () => {
    mockFetch({ scene: movie });
    renderRoute();
    await screen.findByTestId('movie-hero');
    expect(screen.getByTestId('movie-details').className).toMatch(/(^|\s)-mt-16(\s|$)/);
    fireEvent.click(screen.getByRole('button', { name: 'Play' }));
    await screen.findByTestId('scene-player');
    expect(screen.queryByTestId('movie-hero')).toBeNull();
    const details = screen.getByTestId('movie-details');
    expect(details.className).not.toMatch(/-mt-/);
  });

  it('test_edit_route_uses_upstream_editor', async () => {
    session.user = { id: 'admin', authDisabled: true };
    mockFetch({ scene: movie });
    renderRoute();
    const edit = await screen.findByRole('link', { name: 'Edit movie' });
    expect(edit).toHaveAttribute('href', `/scene/${SCENE_ID}/edit`);
  });

  it('hides Edit from a non-admin', async () => {
    mockFetch({ scene: movie });
    renderRoute();
    await screen.findByRole('heading', { name: 'Die Hard' });
    expect(screen.queryByRole('link', { name: 'Edit movie' })).toBeNull();
  });

  it('test_non_movie_scene_renders_upstream_page', async () => {
    mockFetch({ movieLibraries: [otherLibraryId], scene: { ...movie, title: 'Fixture clip' } });
    renderRoute();
    expect(await screen.findByRole('heading', { name: 'Fixture clip' })).toBeInTheDocument();
    // Upstream's page embeds its player at once; the movie page waits for Play.
    expect(await screen.findByTestId('scene-player')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Play' })).toBeNull();
  });

  it('falls back to the upstream page when the config fetch fails', async () => {
    mockFetch({ configStatus: 500, scene: { ...movie, title: 'Fixture clip' } });
    renderRoute();
    expect(await screen.findByRole('heading', { name: 'Fixture clip' })).toBeInTheDocument();
    expect(await screen.findByTestId('scene-player')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Play' })).toBeNull();
  });

  it('disables Play with a reason when no file is available', async () => {
    mockFetch({ scene: { ...movie, editions: [] } });
    renderRoute();
    expect(await screen.findByRole('button', { name: 'Play' })).toBeDisabled();
    expect(screen.getByText(/No playable file is connected to this movie/)).toBeInTheDocument();
  });

  it('test_play_passes_resume_props_to_player', async () => {
    mockFetch({ scene: movie });
    renderRoute();
    fireEvent.click(await screen.findByRole('button', { name: 'Play' }));
    await screen.findByTestId('scene-player');
    expect(player.props).toMatchObject({
      libraryId: LIBRARY_ID,
      sceneId: SCENE_ID,
      renditionId: 'rendition-1',
      keepSavedResume: true,
      autoPlay: true,
    });
    expect(typeof player.props?.resumeAccountEpoch).toBe('number');
  });

  it('test_mini_player_handoff_resumes_from_live_position', async () => {
    const protection = { token: 'protect' };
    mini.session = {
      sceneId: SCENE_ID,
      currentTime: 123,
      isPlaying: true,
      keepSavedResume: true,
      coreResumeProtection: protection,
    };
    mockFetch({ scene: movie });
    renderRoute();
    // The movie is already playing in the mini player: the page player takes over without Play.
    await screen.findByTestId('scene-player');
    expect(player.props).toMatchObject({
      libraryId: LIBRARY_ID,
      initialPosition: 123,
      keepSavedResume: true,
      autoPlay: true,
    });
    expect(player.props?.coreResumeProtection).toBe(protection);
    expect(typeof player.props?.resumeAccountEpoch).toBe('number');
  });
});

const OTHER_ID = '00000000-0000-4000-8000-0000000000b2';

const RecordingLayout: React.FC = () => {
  useRecordBackOrigins();
  return <Outlet />;
};

const OriginPages: React.FC = () => {
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  if (pathname === `/scene/${SCENE_ID}`) return <BloemSceneRoute />;
  return (
    <div>
      <h1>Origin page</h1>
      <Link to="/scene/$id" params={{ id: SCENE_ID }}>
        Open the movie
      </Link>
    </div>
  );
};

describe('MoviePage back link', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    mini.session = undefined;
    resetBackOriginsForTest();
    vi.stubGlobal('IntersectionObserver', InertIntersectionObserver);
    appQueryClient.clear();
    appQueryClient.setQueryData(queryKeys.session(), null);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  const openFrom = async (origin: string) => {
    mockFetch({ scene: movie });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = render(
      <QueryClientProvider client={client}>
        <SettingsProvider>
          <SurfaceProvider>
            <FavoritesProvider>
              <TanStackRouterTestProvider initialEntries={[origin]} layout={<RecordingLayout />}>
                <OriginPages />
              </TanStackRouterTestProvider>
            </FavoritesProvider>
          </SurfaceProvider>
        </SettingsProvider>
      </QueryClientProvider>
    );
    fireEvent.click(await screen.findByRole('link', { name: 'Open the movie' }));
    await screen.findByRole('heading', { name: 'Die Hard' });
    return view;
  };

  it('test_back_link_from_movies_grid_says_movies', async () => {
    const { container } = await openFrom('/scenes');
    expect(screen.getByRole('link', { name: 'Back to movies' })).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
  });

  it('test_back_link_from_another_movie_says_movie', async () => {
    const { container } = await openFrom(`/scene/${OTHER_ID}`);
    expect(screen.getByRole('link', { name: 'Back to movie' })).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
  });

  it('keeps upstream wording for other origins', async () => {
    await openFrom('/search');
    expect(screen.getByRole('link', { name: 'Back to search' })).toBeInTheDocument();
  });
});
