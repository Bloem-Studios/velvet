import React from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Link, Outlet, useRouter, useRouterState } from '@tanstack/react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import CanonicalSceneDetail from '../CanonicalSceneDetail';
import BackLink from '../../../components/BackLink';
import { SurfaceProvider } from '../../context/SurfaceProvider';
import { SettingsProvider } from '../../context/SettingsProvider';
import { FavoritesProvider } from '../../context/FavoritesProvider';
import { queryClient as appQueryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { useRecordBackOrigins } from '../../../platform/router/backOrigin';
import {
  resetBackOriginsForTest,
  useBackOriginTitle,
} from '../../../platform/router/backOriginTitles';
import { LIBRARY_ID, SCENE_ID, createFixtureNetwork } from '../../../perf/fixtureNetwork';
import { resetVRLayoutRechecks } from '../vrLayoutRecheck';

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', authDisabled: true },
    isLoading: false,
    isAuthenticated: true,
  }),
}));
vi.mock('../../../components/CanonicalPlaybackPlayer', () => ({
  default: () => <div data-testid="scene-player" />,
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

const SCENE_TITLE = 'Fixture scene 1';

// Layout's part in back navigation: it records every entry the app shows.
const RecordingLayout: React.FC = () => {
  useRecordBackOrigins();
  return <Outlet />;
};

// The performer and studio pages' back link, as CanonicalEntityDetail renders it.
const EntityPage: React.FC<{ kind: 'performer' | 'studio'; name: string }> = ({ kind, name }) => {
  useBackOriginTitle(name);
  return (
    <article>
      <BackLink
        fallbackTo={kind === 'performer' ? '/performers' : '/studios'}
        fallbackLibrary={LIBRARY_ID}
        fallbackLabel={kind === 'performer' ? 'Back to performers' : 'Back to studios'}
      />
      <h1>{name}</h1>
    </article>
  );
};

let navigateTo: (to: string) => void = () => undefined;

const Pages: React.FC = () => {
  const router = useRouter();
  navigateTo = (to) => void router.navigate({ to: to as never });
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  if (pathname === '/') {
    return (
      <div>
        <h1>Home page</h1>
        <Link to="/scene/$id" params={{ id: SCENE_ID }}>
          Open scene
        </Link>
      </div>
    );
  }
  if (pathname === `/scene/${SCENE_ID}`)
    return <CanonicalSceneDetail requestedSceneId={SCENE_ID} />;
  if (pathname === '/performer/p1') return <EntityPage kind="performer" name="Cleo Mercer" />;
  if (pathname === '/studio/st1') return <EntityPage kind="studio" name="Blue Studio" />;
  return <h1>{pathname}</h1>;
};

const renderAt = (entry: string) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsProvider>
        <SurfaceProvider>
          <FavoritesProvider>
            <TanStackRouterTestProvider initialEntries={[entry]} layout={<RecordingLayout />}>
              <Pages />
            </TanStackRouterTestProvider>
          </FavoritesProvider>
        </SurfaceProvider>
      </SettingsProvider>
    </QueryClientProvider>
  );
};

const scenePage = async () => {
  await screen.findByTestId('scene-player');
  return screen.findByRole('heading', { name: SCENE_TITLE });
};

// The real scene page carries the back link and names itself
// for the next page's.
describe('CanonicalSceneDetail back link', () => {
  beforeEach(() => {
    resetBackOriginsForTest();
    resetVRLayoutRechecks();
    window.localStorage.clear();
    vi.stubGlobal('IntersectionObserver', InertIntersectionObserver);
    appQueryClient.clear();
    appQueryClient.setQueryData(queryKeys.session(), null);
    const network = createFixtureNetwork();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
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

  it('goes to the scene list of its library when the scene was opened directly', async () => {
    renderAt(`/scene/${SCENE_ID}`);
    await scenePage();
    const back = screen.getByRole('link', { name: 'Back to scenes' });
    expect(back).toHaveAttribute('href', `/scenes?library=${LIBRARY_ID}`);
    expect(back.className).toContain('min-h-[44px]');
  });

  it('follows Home → scene → performer → studio back one named page at a time', async () => {
    renderAt('/');
    fireEvent.click(await screen.findByRole('link', { name: 'Open scene' }));
    await scenePage();
    expect(screen.getByRole('link', { name: 'Back to Home' })).toBeInTheDocument();

    act(() => navigateTo('/performer/p1'));
    await screen.findByRole('heading', { name: 'Cleo Mercer' });
    expect(screen.getByRole('link', { name: `Back to ${SCENE_TITLE}` })).toBeInTheDocument();
    act(() => navigateTo('/studio/st1'));
    await screen.findByRole('heading', { name: 'Blue Studio' });

    fireEvent.click(screen.getByRole('link', { name: 'Back to Cleo Mercer' }));
    await screen.findByRole('heading', { name: 'Cleo Mercer' });
    fireEvent.click(await screen.findByRole('link', { name: `Back to ${SCENE_TITLE}` }));
    await scenePage();
    fireEvent.click(await screen.findByRole('link', { name: 'Back to Home' }));
    expect(await screen.findByRole('heading', { name: 'Home page' })).toBeInTheDocument();
  });
});
