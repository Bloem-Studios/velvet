import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import Search from '../Search';

const searchVelvetCatalog = vi.fn();
const getVelvetCatalogStatistics = vi.fn();
const listVelvetLibraries = vi.fn();

vi.mock('../../../platform/velvet/catalogDiscoverySdk', () => ({
  searchVelvetCatalog: (...args: unknown[]) => searchVelvetCatalog(...args),
  getVelvetCatalogStatistics: (...args: unknown[]) => getVelvetCatalogStatistics(...args),
}));
vi.mock('../../../platform/velvet/canonicalScenesSdk', () => ({
  listVelvetLibraries: (...args: unknown[]) => listVelvetLibraries(...args),
}));
vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: { roles: ['user'] } }),
}));

const renderSearch = (initialEntry = '/search') => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <TanStackRouterTestProvider initialEntries={[initialEntry]}>
        <Search />
      </TanStackRouterTestProvider>
    </QueryClientProvider>
  );
};

describe('canonical catalog search', () => {
  beforeEach(() => {
    localStorage.clear();
    listVelvetLibraries.mockResolvedValue([{ id: 'library-1', name: 'Library' }]);
    getVelvetCatalogStatistics.mockResolvedValue({});
    searchVelvetCatalog.mockResolvedValue({
      items: [
        {
          kind: 'scene',
          id: 'scene-1',
          title: 'Scene One',
          subtitle: '',
          createdAt: '2026-08-12T00:00:00Z',
          updatedAt: '2026-08-12T00:00:00Z',
          target: { type: 'detail', entityKind: 'scene', entityId: 'scene-1' },
        },
      ],
      counts: { scene: 1, performer: 0, studio: 0, tag: 0 },
      nextCursor: null,
    });
  });

  it('renders generated-contract results and keeps physical kinds hidden from users', async () => {
    renderSearch('/search?q=Scene');

    expect(await screen.findByRole('link', { name: /Scene One/ })).toHaveAttribute(
      'href',
      '/scene/scene-1'
    );
    expect(screen.getByRole('button', { name: /Scenes/ })).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Files/ })).toBeNull();
    expect(searchVelvetCatalog).toHaveBeenCalledWith(
      'library-1',
      expect.objectContaining({ query: 'Scene' }),
      expect.any(AbortSignal)
    );
  });

  it('offers local saved-view controls without requesting server user data', async () => {
    renderSearch();
    expect(await screen.findByRole('button', { name: 'Save locally' })).toBeDisabled();
    expect(screen.getByLabelText('View name')).toBeTruthy();
  });
});
