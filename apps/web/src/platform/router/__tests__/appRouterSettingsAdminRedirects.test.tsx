import React from 'react';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createAppRouter } from '../appRouter';

// Client policy and People Identification moved from Settings to Administration.
// Their old addresses, from bookmarks and native or deep links, open the new Administration
// sections instead of a missing page. Under a second each.

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    isAuthenticated: true,
    isLoading: false,
    user: { id: 'admin', name: 'Admin', authDisabled: true },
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

vi.mock('../../../app/pages/Admin', () => ({ default: () => <h1>Administration page</h1> }));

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

describe('the old Settings addresses of the administration pages', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );
  });

  afterEach(() => vi.unstubAllGlobals());

  it.each([
    ['/settings/client-policy', 'client-policy'],
    ['/settings/people-identification', 'people-identification'],
  ])('%s opens Administration at #%s', async (path, hash) => {
    const router = renderAppRouter(path);
    await screen.findByRole('heading', { name: 'Administration page' });
    expect(router.state.location.pathname).toBe('/admin');
    expect(router.state.location.hash).toBe(hash);
  });
});
