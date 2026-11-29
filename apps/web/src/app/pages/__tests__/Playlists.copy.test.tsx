import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import Playlists from '../Playlists';

import { observeOfflineAccount } from '../../../modules/user-data/accountState';
vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    isAuthenticated: true,
  }),
}));

vi.mock('../../context/SettingsProvider', () => ({
  useSettings: () => ({
    recommendationMode: 'smart',
  }),
}));

vi.mock('../../../components/SmartImage', () => ({
  default: ({ alt }: { alt: string }) => <img alt={alt} />,
}));

describe('Playlists page copy', () => {
  beforeEach(() => {
    observeOfflineAccount(null);
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url) => ({
        ok: true,
        json: async () =>
          url === '/auth/user' ? { authenticated: false, user: null } : { playlists: [] },
      }))
    );
  });

  it('shows the collection feature as Lists while preserving the playlists route', async () => {
    const queryClient = new QueryClient();

    render(
      <QueryClientProvider client={queryClient}>
        <TanStackRouterTestProvider initialEntries={['/playlists']}>
          <Playlists />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByRole('heading', { name: 'Lists' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Lists' }).getAttribute('href')).toBe('/playlists');
    expect(screen.queryByText('Playlists')).toBeNull();
    expect(await screen.findByText('Create your first list')).toBeTruthy();
  });
});
