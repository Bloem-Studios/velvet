import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import Playlists from '../Playlists';

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ isAuthenticated: true }),
}));

vi.mock('../../context/SettingsProvider', () => ({
  useSettings: () => ({ recommendationMode: 'smart' }),
}));

vi.mock('../../../platform/query/playlistQueryOptions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../platform/query/playlistQueryOptions')>()),
  playlistsQueryOptions: () => ({
    queryKey: ['playlists', 'failing'],
    queryFn: async () => {
      throw new Error('lists unavailable');
    },
  }),
}));

// Screen readers hear a failure without hunting for it (accessible-error-announcement).
describe('Playlists errors', () => {
  it('announces a failed list load through a live region', async () => {
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <TanStackRouterTestProvider initialEntries={['/playlists']}>
          <Playlists />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    );

    expect((await screen.findByRole('alert')).textContent).toMatch(/load your lists/);
  });
});
