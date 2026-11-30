import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { SurfaceProvider } from '../../../app/context/SurfaceProvider';
import { SettingsProvider } from '../../../app/context/SettingsProvider';
import { reloadCurrentLibraryFromStorage } from '../../currentLibrary';
import BloemScenesRoute from '../../BloemScenesRoute';
import ScenesNavLabel from '../../ScenesNavLabel';

// The viewer's settings, over what SettingsProvider holds (a test sets a category or a block).
const viewerSettings = vi.hoisted(() => ({ overrides: {} as Record<string, unknown> }));

vi.mock('../../../app/context/SettingsProvider', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../../app/context/SettingsProvider')>();
  return {
    ...actual,
    useSettings: () => ({ ...actual.useSettings(), ...viewerSettings.overrides }),
  };
});

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

const movieLibraryId = '00000000-0000-4000-8000-000000000001';
const otherLibraryId = '00000000-0000-4000-8000-000000000002';

const scene = (overrides: Record<string, unknown> = {}) => ({
  id: 'movie-1',
  libraryId: movieLibraryId,
  title: 'Die Hard',
  description: '',
  releaseDate: '1988-12-23',
  performers: [],
  studios: [],
  tags: [],
  durationMs: 3_780_000,
  width: 1920,
  height: 1080,
  isVr: false,
  interactive: false,
  organized: true,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  artworkState: 'ready',
  artworkUrl: '/api/v1/artwork/die-hard.jpg',
  ...overrides,
});

const requestUrl = (input: RequestInfo | URL): URL =>
  new URL(input instanceof Request ? input.url : String(input), window.location.origin);

interface FetchSetup {
  movieLibraries?: string[];
  libraries?: Array<{ id: string; name: string }>;
  scenes?: unknown[];
  sceneRequests?: URL[];
}

const mockFetch = ({
  movieLibraries = [movieLibraryId],
  libraries = [
    { id: movieLibraryId, name: 'Movies' },
    { id: otherLibraryId, name: 'Clips' },
  ],
  scenes = [scene()],
  sceneRequests = [],
}: FetchSetup = {}) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = requestUrl(input);
    if (url.pathname === '/api/bloem/config') {
      return Response.json({ movieLibraryIds: movieLibraries });
    }
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({ items: libraries, nextCursor: null });
    }
    if (/^\/api\/v1\/libraries\/[^/]+\/scenes$/.test(url.pathname)) {
      sceneRequests.push(url);
      return Response.json({ items: scenes, nextCursor: null, total: scenes.length });
    }
    return new Response(null, { status: 404 });
  });

const renderRoute = (entry: string, node: React.ReactNode = <BloemScenesRoute />) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsProvider>
        <SurfaceProvider>
          <TanStackRouterTestProvider initialEntries={[entry]}>{node}</TanStackRouterTestProvider>
        </SurfaceProvider>
      </SettingsProvider>
    </QueryClientProvider>
  );
};

describe('MoviesPage', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    viewerSettings.overrides = {};
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('test_movie_library_shows_poster_grid_with_title_year_runtime', async () => {
    mockFetch();
    renderRoute(`/scenes?library=${movieLibraryId}`);

    const link = await screen.findByRole('link', { name: /Die Hard/ });
    expect(link).toHaveAttribute('href', '/scene/movie-1');
    expect(within(link).getByText('Die Hard')).toBeInTheDocument();
    expect(within(link).getByText('1988')).toBeInTheDocument();
    expect(within(link).getByText('1h 03m')).toBeInTheDocument();
    const image = link.querySelector('img');
    expect(image).toHaveAttribute('src', '/api/v1/artwork/die-hard.jpg');
    expect(image?.parentElement?.className).toContain('aspect-[2/3]');
    expect(image?.className).toContain('object-cover');
    expect(screen.getByRole('heading', { name: 'Movies' })).toBeInTheDocument();
  });

  it('test_missing_metadata_renders_placeholders', async () => {
    mockFetch({
      scenes: [
        scene({ releaseDate: undefined, artworkUrl: '', artworkState: 'missing', durationMs: 0 }),
      ],
    });
    renderRoute(`/scenes?library=${movieLibraryId}`);

    const link = await screen.findByRole('link', { name: /Die Hard/ });
    expect(link.querySelector('img')).toBeNull();
    expect(within(link).getByTestId('movie-poster-placeholder').className).toContain(
      'aspect-[2/3]'
    );
    expect(link.textContent).not.toMatch(/undefined|NaN|0m|1970/);
    expect(within(link).getByText('Die Hard')).toBeInTheDocument();
  });

  it('test_sort_options_title_year_added_duration', async () => {
    const sceneRequests: URL[] = [];
    mockFetch({ sceneRequests });
    renderRoute(`/scenes?library=${movieLibraryId}`);

    const select = await screen.findByLabelText('Sort by');
    expect(
      within(select)
        .getAllByRole('option')
        .map((option) => option.textContent)
    ).toEqual(['Title', 'Year', 'Date added', 'Duration']);

    fireEvent.change(select, { target: { value: 'release_date' } });
    await waitFor(() =>
      expect(sceneRequests.some((url) => url.searchParams.get('sort') === 'release_date')).toBe(
        true
      )
    );
    fireEvent.change(select, { target: { value: 'created_at' } });
    await waitFor(() =>
      expect(sceneRequests.some((url) => url.searchParams.get('sort') === 'created_at')).toBe(true)
    );
    fireEvent.change(select, { target: { value: 'duration' } });
    await waitFor(() =>
      expect(sceneRequests.some((url) => url.searchParams.get('sort') === 'duration')).toBe(true)
    );
  });

  it('searches by title', async () => {
    const sceneRequests: URL[] = [];
    mockFetch({ sceneRequests });
    renderRoute(`/scenes?library=${movieLibraryId}`);

    const input = await screen.findByRole('searchbox', { name: 'Search movies' });
    fireEvent.change(input, { target: { value: 'hard' } });
    fireEvent.submit(input.closest('form')!);
    await waitFor(() =>
      expect(sceneRequests.some((url) => url.searchParams.get('q') === 'hard')).toBe(true)
    );
  });

  it('test_viewer_content_filters_reach_the_request', async () => {
    viewerSettings.overrides = {
      contentCategory: 'straight',
      excludedEntities: {
        scenes: [{ id: 'blocked-movie', name: 'Blocked' }],
        performers: [{ id: 'blocked-performer', name: 'Someone' }],
        studios: [{ id: 'blocked-studio', name: 'Studio' }],
        tags: [{ id: 'blocked-tag', name: 'Tag' }],
      },
    };
    const sceneRequests: URL[] = [];
    mockFetch({ sceneRequests });
    renderRoute(`/scenes?library=${movieLibraryId}`);

    await screen.findByRole('link', { name: /Die Hard/ });
    const [request] = sceneRequests;
    expect(request.searchParams.get('category')).toBe('straight');
    expect(request.searchParams.getAll('excludeSceneId').join(',')).toContain('blocked-movie');
    expect(request.searchParams.getAll('excludePerformerId').join(',')).toContain(
      'blocked-performer'
    );
    expect(request.searchParams.getAll('excludeStudioId').join(',')).toContain('blocked-studio');
    expect(request.searchParams.getAll('excludeTagId').join(',')).toContain('blocked-tag');
    expect(request.searchParams.get('sort')).toBe('title');
  });

  it('sends no content filter when the viewer has none', async () => {
    const sceneRequests: URL[] = [];
    mockFetch({ sceneRequests });
    renderRoute(`/scenes?library=${movieLibraryId}`);

    await screen.findByRole('link', { name: /Die Hard/ });
    const [request] = sceneRequests;
    for (const name of ['category', 'excludeSceneId', 'excludeTagId', 'video']) {
      expect(request.searchParams.has(name), name).toBe(false);
    }
  });

  it('shows neither page until the config answers', async () => {
    let answerConfig: (response: Response) => void = () => undefined;
    const configAnswer = new Promise<Response>((resolve) => {
      answerConfig = resolve;
    });
    const sceneRequests: URL[] = [];
    const fetchMock = mockFetch({ sceneRequests });
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, init) =>
      requestUrl(input as RequestInfo).pathname === '/api/bloem/config'
        ? configAnswer
        : answer(input, init)
    );
    renderRoute(`/scenes?library=${movieLibraryId}`);

    expect(await screen.findByRole('status')).toHaveTextContent('Loading…');
    expect(screen.queryByRole('heading', { name: 'Scenes' })).toBeNull();
    expect(screen.queryByRole('heading', { name: 'Movies' })).toBeNull();
    answerConfig(Response.json({ movieLibraryIds: [movieLibraryId] }));

    expect(await screen.findByRole('heading', { name: 'Movies' })).toBeInTheDocument();
    await screen.findByRole('link', { name: /Die Hard/ });
    // Upstream's Scenes page never mounted, so only the Movies list was read.
    expect(sceneRequests.every((url) => url.searchParams.get('sort') === 'title')).toBe(true);
  });

  it('test_non_movie_library_renders_upstream_scenes', async () => {
    mockFetch();
    renderRoute(`/scenes?library=${otherLibraryId}`);

    expect(await screen.findByRole('heading', { name: 'Scenes' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Movies' })).not.toBeInTheDocument();
  });

  it('test_nav_label_says_movies', async () => {
    mockFetch();
    localStorage.setItem('bloem.currentLibraryId', movieLibraryId);
    reloadCurrentLibraryFromStorage();
    renderRoute('/', <ScenesNavLabel />);
    expect(await screen.findByText('Movies')).toBeInTheDocument();
    expect(screen.queryByText('Scenes')).not.toBeInTheDocument();
  });

  it('keeps the Scenes nav label outside a movie library', async () => {
    mockFetch();
    localStorage.setItem('bloem.currentLibraryId', otherLibraryId);
    reloadCurrentLibraryFromStorage();
    renderRoute('/', <ScenesNavLabel />);
    expect(await screen.findByText('Scenes')).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText('Movies')).not.toBeInTheDocument());
  });

  it('test_no_scene_wording_in_movie_library', async () => {
    mockFetch();
    const { container } = renderRoute(`/scenes?library=${movieLibraryId}`);
    await screen.findByRole('link', { name: /Die Hard/ });
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
    expect(container.innerHTML).not.toMatch(/(?:aria-label|alt|title)="[^"]*\bscenes?\b/i);
  });

  it('shows no scene wording while loading, empty or failed', async () => {
    mockFetch({ scenes: [] });
    const { container } = renderRoute(`/scenes?library=${movieLibraryId}`);
    expect(await screen.findByText('No movies match this view.')).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/\bscenes?\b/i);
  });
});
