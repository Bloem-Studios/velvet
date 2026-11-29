import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { act, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import CanonicalEntities from '../CanonicalEntities';
import PillNav from '../../../components/PillNav';
import MobileMoreSheet from '../../../components/MobileMoreSheet';
import {
  FEATURED_PREPARING_POLLS,
  FEATURED_PREPARING_POLL_MS,
  featuredCategoriesQuery,
} from '../../../platform/velvet/featuredCategoriesSdk';
import { SurfaceProvider } from '../../context/SurfaceProvider';
import { SettingsProvider } from '../../context/SettingsProvider';

// The content type the viewer chose; the Settings page owns changing it.
const settingsState = vi.hoisted(() => ({
  category: 'all',
  listeners: new Set<() => void>(),
  choose(category: string) {
    this.category = category;
    this.listeners.forEach((listener) => listener());
  },
}));
vi.mock('../../context/SettingsProvider', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../context/SettingsProvider')>();
  const { useSyncExternalStore } = await import('react');
  const subscribe = (listener: () => void) => {
    settingsState.listeners.add(listener);
    return () => settingsState.listeners.delete(listener);
  };
  return {
    ...actual,
    useSettings: () => ({
      ...actual.useSettings(),
      contentCategory: useSyncExternalStore(subscribe, () => settingsState.category),
    }),
  };
});

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

vi.mock('../../context/ClientPolicyProvider', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../context/ClientPolicyProvider')>()),
  useScopedClientPolicy: () => ({ imagesAllowed: true }),
}));

const libraryId = '00000000-0000-4000-8000-000000000001';

const tag = (id: string, name: string, sceneCount: number) => ({
  id,
  libraryId,
  kind: 'tag',
  name,
  description: '',
  sceneCount,
  artworkState: 'missing',
  artworkUrl: '',
  parentId: null,
  createdAt: '2026-08-11T00:00:00Z',
  updatedAt: '2026-08-11T00:00:00Z',
});

const featured = (category: string | null) => ({
  items: [
    {
      tagId: 'tag-vr',
      name: category === 'straight' ? 'Straight VR' : 'Virtual Reality',
      tagIds: ['tag-vr'],
      sceneCount: 4210,
      studioCount: 120,
      pinned: true,
      cover: {
        sceneId: 'scene-1',
        artworkUrl: `/api/v1/libraries/${libraryId}/generated-assets/a/content`,
      },
    },
    {
      tagId: 'tag-doggy',
      name: 'Doggy Style',
      tagIds: ['tag-doggy', 'tag-doggystyle'],
      sceneCount: 3100,
      studioCount: 90,
      pinned: false,
      cover: null,
    },
  ],
  limit: 60,
  overlapThreshold: 0.7,
  computedAt: '2026-11-12T03:00:00Z',
});

const requests: string[] = [];

const mockServer = () =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(
      input instanceof Request ? input.url : String(input),
      window.location.origin
    );
    const path = `${url.pathname}${url.search}`;
    requests.push(path);
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({ items: [{ id: libraryId, name: 'Main library' }], nextCursor: null });
    }
    if (url.pathname === `/api/v1/libraries/${libraryId}/entity-directory`) {
      return Response.json({
        items: [tag('tag-out', 'Outdoor', 12), tag('tag-pov', 'POV', 3100)],
        total: 2,
      });
    }
    if (url.pathname === `/api/v1/libraries/${libraryId}/featured-categories`) {
      return Response.json(featured(url.searchParams.get('category')));
    }
    return new Response(null, { status: 404 });
  });

const renderCategories = (entry = '/categories') => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const element = (
    <QueryClientProvider client={client}>
      <I18nProvider i18n={i18n}>
        <SettingsProvider>
          <SurfaceProvider>
            <TanStackRouterTestProvider initialEntries={[entry]}>
              <CanonicalEntities kind="tag" featured />
            </TanStackRouterTestProvider>
          </SurfaceProvider>
        </SettingsProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  return { view: render(element), element };
};

describe('Categories page', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    requests.length = 0;
    settingsState.category = 'all';
    window.localStorage.clear();
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
        takeRecords() {
          return [];
        }
      }
    );
  });

  it('shows featured tiles in Core’s order above the full tag directory', async () => {
    mockServer();
    renderCategories();

    expect(
      await screen.findByRole('heading', { level: 1, name: 'Categories' })
    ).toBeInTheDocument();
    const featuredSection = (await screen.findByRole('heading', { name: 'Featured' })).closest(
      'section'
    )!;
    const tiles = await within(featuredSection).findAllByRole('link');
    expect(tiles.map((tile) => tile.getAttribute('aria-label'))).toEqual([
      'Virtual Reality, 4,210 scenes',
      'Doggy Style, 3,100 scenes',
    ]);
    // Both kinds of tile keep the library the page shows.
    expect(tiles[0]).toHaveAttribute('href', `/scenes?tags=tag-vr&library=${libraryId}`);
    // A family opens Core's whole stored family, however large.
    expect(tiles[1]).toHaveAttribute(
      'href',
      `/scenes?featuredCategory=tag-doggy&library=${libraryId}`
    );
    expect(screen.getByRole('heading', { level: 2, name: 'All tags' })).toBeInTheDocument();
    expect(await screen.findByRole('link', { name: /Outdoor/ })).toBeInTheDocument();
  });

  it('asks Core for the current content type and never sends viewing history', async () => {
    mockServer();
    renderCategories();
    await screen.findByText('Virtual Reality');
    expect(requests.filter((path) => path.includes('featured-categories'))).toEqual([
      `/api/v1/libraries/${libraryId}/featured-categories`,
    ]);

    act(() => settingsState.choose('straight'));
    expect(await screen.findByText('Straight VR')).toBeInTheDocument();
    expect(requests).toContain(
      `/api/v1/libraries/${libraryId}/featured-categories?category=straight`
    );
    expect(requests.some((path) => path.includes('history'))).toBe(false);
  });

  it('keeps the search results alone while searching the directory', async () => {
    mockServer();
    renderCategories('/categories?q=out');
    expect(await screen.findByRole('link', { name: /Outdoor/ })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Featured' })).toBeNull();
    await waitFor(() =>
      expect(requests.some((path) => path.includes('featured-categories'))).toBe(false)
    );
  });
});

describe('before the first calculation', () => {
  it('says the featured categories are being prepared and looks again for a while', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(
        input instanceof Request ? input.url : String(input),
        window.location.origin
      );
      if (url.pathname === '/api/v1/libraries') {
        return Response.json({
          items: [{ id: libraryId, name: 'Main library' }],
          nextCursor: null,
        });
      }
      if (url.pathname.endsWith('/entity-directory')) return Response.json({ items: [], total: 0 });
      if (url.pathname.endsWith('/featured-categories')) {
        return Response.json({ items: [], limit: 60, overlapThreshold: 0.7, computedAt: null });
      }
      return new Response(null, { status: 404 });
    });
    renderCategories();
    expect(await screen.findByText('Featured categories are being prepared.')).toBeInTheDocument();

    const interval = featuredCategoriesQuery(libraryId, undefined).refetchInterval as (query: {
      state: { data?: { computedAt: string | null }; dataUpdateCount: number };
    }) => number | false;
    expect(interval({ state: { data: { computedAt: null }, dataUpdateCount: 1 } })).toBe(
      FEATURED_PREPARING_POLL_MS
    );
    expect(
      interval({ state: { data: { computedAt: null }, dataUpdateCount: FEATURED_PREPARING_POLLS } })
    ).toBe(false);
    expect(
      interval({ state: { data: { computedAt: '2026-11-12T03:00:00Z' }, dataUpdateCount: 1 } })
    ).toBe(false);
  });
});

describe('navigation label', () => {
  const renderNav = (entry: string) =>
    render(
      <I18nProvider i18n={i18n}>
        <TanStackRouterTestProvider initialEntries={[entry]}>
          <PillNav />
          <MobileMoreSheet isOpen onClose={() => {}} />
        </TanStackRouterTestProvider>
      </I18nProvider>
    );

  it('names the tag browse destination Categories, after Galleries, in both menus', async () => {
    renderNav('/tags');
    const links = await screen.findAllByRole('link', { name: 'Categories' });
    expect(links.length).toBeGreaterThanOrEqual(2);
    for (const link of links) expect(link).toHaveAttribute('href', '/categories');
    expect(screen.queryByRole('link', { name: 'Tags' })).toBeNull();

    const primary = screen.getByRole('navigation', { name: 'Main navigation' });
    const labels = within(primary)
      .getAllByRole('link')
      .map((link) => link.textContent);
    expect(labels.indexOf('Categories')).toBe(labels.indexOf('Galleries') + 1);

    // The mobile More sheet keeps the same order: Galleries, then Categories.
    const sheetLabels = Array.from(document.querySelectorAll('a'))
      .filter((link) => !primary.contains(link))
      .map((link) => link.textContent?.trim());
    expect(sheetLabels.indexOf('Galleries')).toBeGreaterThanOrEqual(0);
    expect(sheetLabels.indexOf('Categories')).toBe(sheetLabels.indexOf('Galleries') + 1);
  });
});
