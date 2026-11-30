import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { SurfaceProvider } from '../../../app/context/SurfaceProvider';
import { SettingsProvider } from '../../../app/context/SettingsProvider';
import { reloadCurrentLibraryFromStorage } from '../../currentLibrary';
import BloemScenesRoute from '../../BloemScenesRoute';

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

const vrLibraryId = '00000000-0000-4000-8000-000000000002';
const otherLibraryId = '00000000-0000-4000-8000-000000000003';

const scene = (title: string, projection: string, stereoLayout: string) => ({
  id: `scene-${title}`,
  libraryId: vrLibraryId,
  title,
  description: '',
  performers: [],
  studios: [],
  tags: [],
  durationMs: 60_000,
  width: 3840,
  height: 1920,
  cardRendition: { id: `r-${title}`, qualityClass: '4k', projection },
  isVr: projection !== 'rectilinear',
  interactive: false,
  organized: true,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  artworkState: 'ready',
  artworkUrl: '',
  projections: [projection],
  presentationFormats: [{ projection, stereoLayout, eyeOrder: 'left_right' }],
});

const SCENES = [
  scene('Half', 'equirectangular_180', 'side_by_side'),
  scene('Sphere', 'equirectangular_360', 'top_bottom'),
  scene('Cube', 'cubemap_360', 'mono'),
  scene('Lens', 'fisheye_200', 'side_by_side'),
  scene('Flat', 'rectilinear', 'mono'),
];

const requestUrl = (input: RequestInfo | URL): URL =>
  new URL(input instanceof Request ? input.url : String(input), window.location.origin);

const mockFetch = (sceneRequests: URL[] = [], scenes: unknown[] = SCENES) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = requestUrl(input);
    if (url.pathname === '/api/bloem/config') {
      return Response.json({ movieLibraryIds: [], vrLibraryIds: [vrLibraryId] });
    }
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({
        items: [
          { id: vrLibraryId, name: 'VR' },
          { id: otherLibraryId, name: 'Clips' },
        ],
        nextCursor: null,
      });
    }
    if (/^\/api\/v1\/libraries\/[^/]+\/scenes$/.test(url.pathname)) {
      sceneRequests.push(url);
      return Response.json({ items: scenes, nextCursor: null, total: scenes.length });
    }
    return new Response(null, { status: 404 });
  });

const renderRoute = (entry: string) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsProvider>
        <SurfaceProvider>
          <TanStackRouterTestProvider initialEntries={[entry]}>
            <BloemScenesRoute />
          </TanStackRouterTestProvider>
        </SurfaceProvider>
      </SettingsProvider>
    </QueryClientProvider>
  );
};

const shownTitles = () =>
  screen
    .getAllByRole('link', { name: /^Open / })
    .map((link) => link.getAttribute('aria-label')!.replace(/^Open /, ''));

describe('VR library format chips', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('test_vr_format_filter_chips', async () => {
    const sceneRequests: URL[] = [];
    mockFetch(sceneRequests);
    renderRoute(`/scenes?library=${vrLibraryId}`);

    // Upstream's Scenes page, headed with the library's name, with the format chips above it.
    expect(await screen.findByRole('heading', { name: 'VR' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Scenes' })).toBeNull();
    const chips = screen.getByRole('group', { name: 'VR format' });
    const chip = (name: string) => within(chips).getByRole('button', { name });
    expect(
      within(chips)
        .getAllByRole('button')
        .map((button) => button.textContent)
    ).toEqual(['All', '180°', '360°', 'Fisheye']);
    await screen.findByRole('link', { name: 'Open Half' });
    expect(chip('All')).toHaveAttribute('aria-pressed', 'true');
    expect(shownTitles()).toEqual(['Half', 'Sphere', 'Cube', 'Lens', 'Flat']);

    fireEvent.click(chip('180°'));
    expect(chip('180°')).toHaveAttribute('aria-pressed', 'true');
    expect(chip('All')).toHaveAttribute('aria-pressed', 'false');
    expect(shownTitles()).toEqual(['Half']);

    fireEvent.click(chip('360°'));
    expect(shownTitles()).toEqual(['Sphere', 'Cube']);

    fireEvent.click(chip('Fisheye'));
    expect(shownTitles()).toEqual(['Lens']);

    fireEvent.click(chip('All'));
    expect(shownTitles()).toEqual(['Half', 'Sphere', 'Cube', 'Lens', 'Flat']);

    // Client-side over the loaded page: the chips never change what is asked of the server.
    expect(new Set(sceneRequests.map((url) => url.search)).size).toBe(1);
  });

  it('shows upstream empty state when no loaded scene has the format', async () => {
    // Only a flat and a 180° scene loaded: the 360° chip leaves nothing to show.
    mockFetch([], [SCENES[0], SCENES[4]]);
    renderRoute(`/scenes?library=${vrLibraryId}`);
    await screen.findByRole('link', { name: 'Open Half' });

    const chips = screen.getByRole('group', { name: 'VR format' });
    fireEvent.click(within(chips).getByRole('button', { name: '360°' }));
    expect(screen.queryAllByRole('link', { name: /^Open / })).toEqual([]);
    expect(screen.getByText('No canonical scenes match this view.')).toBeInTheDocument();
  });

  it('shows no format chips outside a VR library', async () => {
    mockFetch();
    renderRoute(`/scenes?library=${otherLibraryId}`);

    expect(await screen.findByRole('heading', { name: 'Scenes' })).toBeInTheDocument();
    await screen.findByRole('link', { name: 'Open Half' });
    expect(screen.queryByRole('group', { name: 'VR format' })).toBeNull();
    expect(shownTitles()).toHaveLength(5);
  });
});
