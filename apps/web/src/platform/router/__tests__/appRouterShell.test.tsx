import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createAppRouter } from '../appRouter';

// Counts how many times the app shell's mini player provider mounts. It must
// mount once and stay mounted while the user moves between shell pages.
const shellMounts = vi.hoisted(() => ({ count: 0 }));
const scenesPage = vi.hoisted(() => ({ crashes: false }));

vi.mock('../../../app/context/PersistentMiniPlayerProvider', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('../../../app/context/PersistentMiniPlayerProvider')>();
  const CountingProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
    React.useEffect(() => {
      shellMounts.count += 1;
    }, []);
    return <actual.PersistentMiniPlayerProvider>{children}</actual.PersistentMiniPlayerProvider>;
  };
  return { ...actual, PersistentMiniPlayerProvider: CountingProvider };
});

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
vi.mock('../../../app/pages/CanonicalScenes', () => ({
  default: () => {
    if (scenesPage.crashes) throw new Error('Scenes page crashed');
    return <h1>Scenes page</h1>;
  },
}));
vi.mock('../../../app/pages/CanonicalSceneDetail', () => ({
  default: () => <h1>Scene detail page</h1>,
}));
vi.mock('../../../app/pages/CanonicalEntities', () => ({
  default: ({ kind, featured }: { kind: string; featured?: boolean }) => (
    <h1>{featured ? 'Categories page' : `${kind} directory page`}</h1>
  ),
}));

vi.mock('../../../app/pages/Galleries', () => ({ default: () => <h1>Gallery browse page</h1> }));
vi.mock('../../../app/pages/Images', () => ({ default: () => <h1>Image detail page</h1> }));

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

describe('app router shell', () => {
  beforeEach(() => {
    shellMounts.count = 0;
    scenesPage.crashes = false;
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );
  });

  afterEach(() => vi.unstubAllGlobals());

  it('keeps one Layout and mini player provider mounted across scenes, a scene, performers and Home', async () => {
    const router = renderAppRouter('/scenes');
    await screen.findByRole('heading', { name: 'Scenes page' });
    const main = screen.getByRole('main');
    expect(shellMounts.count).toBe(1);

    await act(() => router.navigate({ to: '/scene/$id', params: { id: 'scene-1' } }));
    await screen.findByRole('heading', { name: 'Scene detail page' });

    await act(() => router.navigate({ to: '/performers' }));
    await screen.findByRole('heading', { name: 'performer directory page' });

    await act(() => router.navigate({ to: '/' }));
    await screen.findByRole('heading', { name: 'Home page' });

    expect(shellMounts.count).toBe(1);
    expect(screen.getByRole('main')).toBe(main);
  });

  it.each(['/images?library=library-1', '/images?library=library-1&image=image-1'])(
    'keeps old image links useful: %s',
    async (path) => {
      const router = renderAppRouter(path);
      const detail = path.includes('&image=');
      await screen.findByRole('heading', {
        name: detail ? 'Image detail page' : 'Gallery browse page',
      });
      expect(router.state.location.pathname).toBe(detail ? '/images' : '/galleries');
      expect(router.state.location.search.library).toBe('library-1');
    }
  );

  // The shell scrolls inside <main>, not the window.
  const scrollMainTo = (main: HTMLElement, top: number) => {
    main.scrollTop = top;
    fireEvent.scroll(main);
  };

  it('resets the main scroll surface to the top when a push opens another page', async () => {
    const router = renderAppRouter('/scenes');
    await screen.findByRole('heading', { name: 'Scenes page' });
    const main = screen.getByRole('main');
    scrollMainTo(main, 400);

    await act(() => router.navigate({ to: '/scene/$id', params: { id: 'scene-1' } }));
    await screen.findByRole('heading', { name: 'Scene detail page' });

    expect(main.scrollTop).toBe(0);
  });

  it("restores each history entry's main scroll position on back and forward", async () => {
    const router = renderAppRouter('/scenes');
    await screen.findByRole('heading', { name: 'Scenes page' });
    const main = screen.getByRole('main');
    scrollMainTo(main, 400);

    await act(() => router.navigate({ to: '/scene/$id', params: { id: 'scene-1' } }));
    await screen.findByRole('heading', { name: 'Scene detail page' });
    scrollMainTo(main, 120);

    await act(() => router.navigate({ to: '/performers' }));
    await screen.findByRole('heading', { name: 'performer directory page' });
    expect(main.scrollTop).toBe(0);

    await act(async () => router.history.back());
    await screen.findByRole('heading', { name: 'Scene detail page' });
    expect(main.scrollTop).toBe(120);

    await act(async () => router.history.back());
    await screen.findByRole('heading', { name: 'Scenes page' });
    expect(main.scrollTop).toBe(400);

    await act(async () => router.history.forward());
    await screen.findByRole('heading', { name: 'Scene detail page' });
    expect(main.scrollTop).toBe(120);
  });

  it('keeps the main scroll position when only the search changes', async () => {
    const router = renderAppRouter('/scenes');
    await screen.findByRole('heading', { name: 'Scenes page' });
    const main = screen.getByRole('main');
    scrollMainTo(main, 400);

    await act(() => router.navigate({ to: '/scenes', search: { q: 'room' } }));
    await screen.findByRole('heading', { name: 'Scenes page' });

    expect(router.state.location.search).toMatchObject({ q: 'room' });
    expect(main.scrollTop).toBe(400);
  });

  it('shows a page crash inside the shell, keeps navigation, and recovers on retry', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined);
    const router = renderAppRouter('/performers');
    await screen.findByRole('heading', { name: 'performer directory page' });
    const main = screen.getByRole('main');
    scenesPage.crashes = true;

    await act(() => router.navigate({ to: '/scenes' }));

    expect(await screen.findByText("We couldn't open this page")).toBeInTheDocument();
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument();
    expect(screen.getByRole('main')).toBe(main);
    expect(shellMounts.count).toBe(1);

    scenesPage.crashes = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));

    expect(await screen.findByRole('heading', { name: 'Scenes page' })).toBeInTheDocument();
    expect(shellMounts.count).toBe(1);
  });

  it('opens Categories at /categories and keeps old /tags links working with their search', async () => {
    const router = renderAppRouter('/categories');
    expect(await screen.findByRole('heading', { name: 'Categories page' })).toBeInTheDocument();

    await act(() => router.navigate({ to: '/tags', search: { q: 'outdoor', letter: 'O' } }));
    expect(await screen.findByRole('heading', { name: 'Categories page' })).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/categories');
    expect(router.state.location.search).toMatchObject({ q: 'outdoor', letter: 'O' });
  });

  it('renders an unknown path as not found inside the shell', async () => {
    renderAppRouter('/no-such-page');

    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeInTheDocument();
    expect(screen.getByRole('main')).toContainElement(
      screen.getByRole('heading', { name: 'Page not found' })
    );
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Back to home' })).toHaveAttribute('href', '/');
  });
});
