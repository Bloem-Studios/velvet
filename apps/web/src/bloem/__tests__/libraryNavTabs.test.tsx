import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { CubeTransparentIcon, FilmIcon } from '@heroicons/react/24/outline';

import PillNav from '../../components/PillNav';
import MobileTabBar from '../../components/MobileTabBar';
import LibrarySwitcher, { LibraryUrlSync } from '../LibrarySwitcher';
import { getCurrentLibraryId, reloadCurrentLibraryFromStorage } from '../currentLibrary';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';

vi.mock('../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ isAuthenticated: true, logout: vi.fn(), user: null }),
}));

const MAIN = '00000000-0000-4000-8000-000000000001';
const VR = '00000000-0000-4000-8000-000000000002';
const MOVIES = '00000000-0000-4000-8000-000000000003';

const THREE_LIBRARIES = [
  { id: MAIN, name: 'Main' },
  { id: VR, name: 'VR' },
  { id: MOVIES, name: 'Films' },
];

const requestUrl = (input: RequestInfo | URL): URL =>
  new URL(input instanceof Request ? input.url : String(input), window.location.origin);

const mockFetch = (libraries: Array<{ id: string; name: string }> = THREE_LIBRARIES) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = requestUrl(input);
    if (url.pathname === '/api/bloem/config') {
      return Response.json({ movieLibraryIds: [MOVIES], vrLibraryIds: [VR] });
    }
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({
        items: libraries.map((library) => ({ ...library, createdAt: '', updatedAt: '' })),
        nextCursor: null,
      });
    }
    return new Response(null, { status: 404 });
  });

const renderShell = (entry: string, node: React.ReactNode) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <TanStackRouterTestProvider initialEntries={[entry]}>{node}</TanStackRouterTestProvider>
    </QueryClientProvider>
  );
};

const mainNav = () => screen.findByRole('navigation', { name: 'Main navigation' });
const mobileNav = () => screen.findByRole('navigation', { name: 'Mobile navigation' });
const isActiveLink = (link: HTMLElement) => link.className.includes('border-crimson-500');

describe('a nav tab per library', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('test_nav_shows_a_tab_per_library_named_after_it', async () => {
    mockFetch();
    renderShell('/', <PillNav />);

    const nav = await mainNav();
    const main = await within(nav).findByRole('link', { name: 'Main' });
    const vr = within(nav).getByRole('link', { name: 'VR' });
    const films = within(nav).getByRole('link', { name: 'Films' });
    expect(main).toHaveAttribute('href', `/scenes?library=${MAIN}`);
    expect(vr).toHaveAttribute('href', `/scenes?library=${VR}`);
    expect(films).toHaveAttribute('href', `/scenes?library=${MOVIES}`);
    // The single Scenes/Movies tab is gone; the library tabs follow Home, in API order.
    expect(within(nav).queryByRole('link', { name: /^(Scenes|Movies)$/ })).toBeNull();
    const labels = within(nav)
      .getAllByRole('link')
      .map((link) => link.textContent);
    expect(labels.slice(0, 4)).toEqual(['Home', 'Main', 'VR', 'Films']);
    // On Home no library tab is active.
    expect([main, vr, films].some(isActiveLink)).toBe(false);
  });

  it('test_vr_tab_uses_vr_icon', async () => {
    mockFetch();
    renderShell('/', <PillNav />);

    // The icons as heroicons draws them, to compare each tab's icon against.
    const iconMarkup = (Icon: React.FC<{ className?: string }>) => {
      const { container, unmount } = render(<Icon />);
      const markup = container.querySelector('svg')!.innerHTML;
      unmount();
      return markup;
    };
    const vrIcon = iconMarkup(CubeTransparentIcon);
    const filmIcon = iconMarkup(FilmIcon);
    expect(vrIcon).not.toBe(filmIcon);

    const nav = await mainNav();
    const tabIcon = (name: string) =>
      within(nav).getByRole('link', { name }).querySelector('svg')!.innerHTML;
    await within(nav).findByRole('link', { name: 'VR' });
    await waitFor(() => expect(tabIcon('VR')).toBe(vrIcon));
    expect(tabIcon('Main')).toBe(filmIcon);
    expect(tabIcon('Films')).toBe(filmIcon);
  });

  it('keeps every tab on the film icon when the gateway names no VR library', async () => {
    const fetchMock = mockFetch();
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation(async (input, init) =>
      requestUrl(input as RequestInfo).pathname === '/api/bloem/config'
        ? Response.json({ movieLibraryIds: [MOVIES] })
        : answer(input, init)
    );
    renderShell('/', <PillNav />);

    const nav = await mainNav();
    await within(nav).findByRole('link', { name: 'VR' });
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(
          ([input]) => requestUrl(input as RequestInfo).pathname === '/api/bloem/config'
        )
      ).toBe(true)
    );
    const { container } = render(<FilmIcon />);
    const filmIcon = container.querySelector('svg')!.innerHTML;
    for (const name of ['Main', 'VR', 'Films']) {
      expect(within(nav).getByRole('link', { name }).querySelector('svg')!.innerHTML).toBe(
        filmIcon
      );
    }
  });

  it('test_active_tab_follows_current_library_and_switcher', async () => {
    mockFetch();
    renderShell(
      '/scenes',
      <>
        <LibrarySwitcher />
        <LibraryUrlSync />
        <PillNav />
      </>
    );

    const nav = await mainNav();
    const tab = (name: string) => within(nav).getByRole('link', { name });
    // No saved choice and no ?library=: the first library is the one shown.
    await within(nav).findByRole('link', { name: 'Main' });
    await waitFor(() => expect(isActiveLink(tab('Main'))).toBe(true));
    expect(isActiveLink(tab('VR'))).toBe(false);

    // Clicking a tab opens that library and makes it the current library everywhere.
    fireEvent.click(tab('VR'));
    await waitFor(() => expect(isActiveLink(tab('VR'))).toBe(true));
    expect(isActiveLink(tab('Main'))).toBe(false);
    await waitFor(() => expect(getCurrentLibraryId()).toBe(VR));
    expect(await screen.findByRole('button', { name: 'Library: VR' })).toBeInTheDocument();

    // Choosing a library in the header switcher moves the active tab too.
    fireEvent.click(screen.getByRole('button', { name: 'Library: VR' }));
    fireEvent.click(screen.getByRole('option', { name: 'Films' }));
    await waitFor(() => expect(isActiveLink(tab('Films'))).toBe(true));
    expect(isActiveLink(tab('VR'))).toBe(false);
    await waitFor(() => expect(getCurrentLibraryId()).toBe(MOVIES));
  });

  it('marks the current library tab on a scene page', async () => {
    mockFetch();
    localStorage.setItem('bloem.currentLibraryId', VR);
    reloadCurrentLibraryFromStorage();
    renderShell('/scene/abc', <PillNav />);

    const nav = await mainNav();
    const vr = await within(nav).findByRole('link', { name: 'VR' });
    expect(isActiveLink(vr)).toBe(true);
    expect(isActiveLink(within(nav).getByRole('link', { name: 'Main' }))).toBe(false);
  });

  it('test_library_tabs_stay_primary_not_in_more', async () => {
    mockFetch();
    // The narrowest desktop nav: compact search open leaves two primary slots upstream.
    renderShell('/', <PillNav compactSearchOpen />);

    const nav = await mainNav();
    await within(nav).findByRole('link', { name: 'Main' });
    const primary = Array.from(nav.children)
      .filter((child) => child.tagName === 'A')
      .map((link) => link.textContent);
    expect(primary).toEqual(['Home', 'Main', 'VR', 'Films']);

    const more = nav.querySelector('details');
    expect(more).not.toBeNull();
    const overflow = within(more as HTMLElement)
      .getAllByRole('link')
      .map((link) => link.textContent);
    expect(overflow).toContain('Performers');
    for (const name of ['Main', 'VR', 'Films']) expect(overflow).not.toContain(name);
  });

  it('test_single_library_keeps_single_scenes_tab', async () => {
    const fetchMock = mockFetch([{ id: MAIN, name: 'Main' }]);
    renderShell(
      '/',
      <>
        <PillNav />
        <MobileTabBar />
      </>
    );

    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([input]) => requestUrl(input).pathname === '/api/v1/libraries')
      ).toBe(true)
    );
    const nav = await mainNav();
    const scenes = await within(nav).findByRole('link', { name: 'Scenes' });
    expect(scenes).toHaveAttribute('href', '/scenes');
    expect(within(nav).queryByRole('link', { name: 'Main' })).toBeNull();
    const primary = Array.from(nav.children)
      .filter((child) => child.tagName === 'A')
      .map((link) => link.textContent);
    expect(primary).toEqual(['Home', 'Scenes', 'Performers']);

    const mobile = await mobileNav();
    expect(within(mobile).getByRole('link', { name: 'Scenes' })).toHaveAttribute('href', '/scenes');
  });

  it('test_mobile_tab_label_is_current_library_name', async () => {
    mockFetch();
    localStorage.setItem('bloem.currentLibraryId', VR);
    reloadCurrentLibraryFromStorage();
    renderShell('/', <MobileTabBar />);

    const mobile = await mobileNav();
    const tab = await within(mobile).findByRole('link', { name: 'VR' });
    expect(tab).toHaveAttribute('href', `/scenes?library=${VR}`);
    // Still one tab for the library: the bar has no room for one per library.
    expect(within(mobile).queryByRole('link', { name: 'Main' })).toBeNull();
    expect(within(mobile).queryByRole('link', { name: 'Films' })).toBeNull();
  });

  it('test_mobile_tab_uses_vr_icon', async () => {
    const iconMarkup = (Icon: React.FC<{ className?: string }>) => {
      const { container, unmount } = render(<Icon />);
      const markup = container.querySelector('svg')!.innerHTML;
      unmount();
      return markup;
    };
    const vrIcon = iconMarkup(CubeTransparentIcon);
    const filmIcon = iconMarkup(FilmIcon);
    mockFetch();
    localStorage.setItem('bloem.currentLibraryId', VR);
    reloadCurrentLibraryFromStorage();
    const { unmount } = renderShell('/', <MobileTabBar />);

    const mobile = await mobileNav();
    const tab = await within(mobile).findByRole('link', { name: 'VR' });
    await waitFor(() => expect(tab.querySelector('svg')!.innerHTML).toBe(vrIcon));
    unmount();

    // Another library keeps the film icon.
    localStorage.setItem('bloem.currentLibraryId', MAIN);
    reloadCurrentLibraryFromStorage();
    renderShell('/', <MobileTabBar />);
    const main = await within(await mobileNav()).findByRole('link', { name: 'Main' });
    expect(main.querySelector('svg')!.innerHTML).toBe(filmIcon);
  });
});
