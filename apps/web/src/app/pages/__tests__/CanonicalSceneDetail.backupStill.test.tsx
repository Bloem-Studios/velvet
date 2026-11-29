import React from 'react';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import CanonicalSceneDetail from '../CanonicalSceneDetail';
import { SurfaceProvider } from '../../context/SurfaceProvider';
import { SettingsProvider } from '../../context/SettingsProvider';
import { FavoritesProvider } from '../../context/FavoritesProvider';
import { queryClient as appQueryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { LIBRARY_ID, SCENE_ID, createFixtureNetwork } from '../../../perf/fixtureNetwork';
import { resetVRLayoutRechecks } from '../vrLayoutRecheck';

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', authDisabled: true },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

// The player shows the poster it is given and its poster content.
vi.mock('../../../components/CanonicalPlaybackPlayer', () => ({
  default: (props: { poster?: string; posterContent?: React.ReactNode }) => (
    <div data-testid="scene-player" data-poster={props.poster ?? ''}>
      {props.posterContent}
    </div>
  ),
}));

vi.mock('../CanonicalSceneEditor', () => ({ default: () => null }));

class InertIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

const backupUrl = `/api/v1/libraries/${LIBRARY_ID}/generated-assets/sprite-1/backup-still?v=abc123`;

const renderDetail = () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsProvider>
        <SurfaceProvider>
          <FavoritesProvider>
            <TanStackRouterTestProvider initialEntries={[`/scene/${SCENE_ID}`]}>
              <CanonicalSceneDetail requestedSceneId={SCENE_ID} />
            </TanStackRouterTestProvider>
          </FavoritesProvider>
        </SurfaceProvider>
      </SettingsProvider>
    </QueryClientProvider>
  );
};

// The scene page and the player show the backup still
// while the cover is held, and when it fails to load (its sprite gone) both give way to the
// placeholder instead of a broken image.
describe('CanonicalSceneDetail backup still', () => {
  beforeEach(() => {
    resetVRLayoutRechecks();
    window.localStorage.clear();
    window.sessionStorage.clear();
    vi.stubGlobal('IntersectionObserver', InertIntersectionObserver);
    appQueryClient.clear();
    appQueryClient.setQueryData(queryKeys.session(), null);
    const network = createFixtureNetwork();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === `/api/v1/scenes/${SCENE_ID}`) {
        const scene = await (await network.fetch(input, init)).json();
        return Response.json({
          ...scene,
          artworkState: 'missing',
          artworkUrl: '',
          artworkWaiting: { backupUrl },
        });
      }
      if (url.pathname.endsWith('/timed-action-candidates') || url.pathname.endsWith('/files')) {
        return Response.json({ items: [] });
      }
      return network.fetch(input, init);
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('shows the backup still, then the placeholder once it fails to load', async () => {
    renderDetail();
    const player = await screen.findByTestId('scene-player');
    await waitFor(() => expect(player).toHaveAttribute('data-poster', backupUrl));
    const still = screen.getByRole('img', { name: /still$/ });
    expect(still).toHaveAttribute('src', backupUrl);
    fireEvent.error(still);
    await waitFor(() => expect(player).toHaveAttribute('data-poster', ''));
    expect(screen.queryByRole('img', { name: /still$/ })).toBeNull();
    expect(screen.getByRole('img', { name: /artwork unavailable$/ })).toBeInTheDocument();
  });
});
