import React from 'react';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createAppRouter } from '../appRouter';

// Velvet Web no longer has a TV browser surface, the /vr headset pages or the
// in-browser VR hub. Their old addresses open Home.

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    isAuthenticated: true,
    isLoading: false,
    user: { id: 'viewer', name: 'Viewer', profile: { roles: ['user'] } },
    logout: vi.fn(),
  }),
}));

vi.mock('../../../config/runtime', () => ({
  configService: {
    getConfigSync: () => ({
      VITE_APP_NAME: 'Velvet',
      VITE_CUSTOM_APP_NAME: '',
      VITE_DISABLE_AUTH: 'false',
      VITE_HIDE_LOGOUT_BUTTON: false,
    }),
  },
}));

vi.mock('../../../components/PillNav', () => ({ default: () => <nav aria-label="Primary" /> }));
vi.mock('../../../components/ContentCategoryDropdown', () => ({ default: () => null }));
vi.mock('../../../components/VideoTypeDropdown', () => ({ default: () => null }));
vi.mock('../../../components/QuickSettingsDropdown', () => ({ default: () => null }));
vi.mock('../../../components/MobileTabBar', () => ({ default: () => null }));
vi.mock('../../../components/UnifiedSearch', () => ({ default: () => null }));
vi.mock('../../../modules/help/HelpLauncher', () => ({ default: () => null }));
vi.mock('../../../components/PersistentMiniPlayerOverlay', () => ({ default: () => null }));

vi.mock('../../../app/pages/Homepage', () => ({ default: () => <h1>Home page</h1> }));

const renderAppRouter = (initialPath: string) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createAppRouter({
    history: createMemoryHistory({ initialEntries: [initialPath] }),
    context: { queryClient },
  });
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
  return router;
};

describe('retired Big Screen, TV, /vr and /hub addresses', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );
  });

  afterEach(() => vi.unstubAllGlobals());

  it.each([
    '/bigscreen',
    '/bigscreen/',
    '/bigscreen/scene/scene-1',
    '/bigscreen/anything/else',
    '/bigscreen-landing',
    '/tv',
    '/tv/',
    '/vr',
    '/vr/',
    '/vr/scene/scene-1',
    '/vr/anything/else',
    '/vr-landing',
    '/hub',
    '/hub/scene/scene-1',
  ])('opens Home instead of a blank page: %s', async (path) => {
    const router = renderAppRouter(path);
    await screen.findByRole('heading', { name: 'Home page' });
    expect(router.state.location.pathname).toBe('/');
  });

  it('still renders not found inside the shell for other unknown addresses', async () => {
    const router = renderAppRouter('/no-such-page');
    expect(await screen.findByRole('heading', { name: /not found/i })).toBeTruthy();
    expect(router.state.location.pathname).toBe('/no-such-page');
  });
});
