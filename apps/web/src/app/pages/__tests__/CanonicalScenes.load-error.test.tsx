import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import CanonicalScenes from '../CanonicalScenes';
import { SurfaceProvider } from '../../context/SurfaceProvider';
import { SettingsProvider } from '../../context/SettingsProvider';

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

const libraryId = '00000000-0000-4000-8000-000000000001';

const requestPath = (input: RequestInfo | URL): string => {
  const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
  return `${url.pathname}${url.search}`;
};

describe('canonical scenes load error', () => {
  afterEach(() => vi.restoreAllMocks());

  it('shows only the error with a retry when scenes fail to load, then recovers', async () => {
    let scenesFail = true;
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = requestPath(input);
      if (url.startsWith('/api/v1/libraries?')) {
        return Response.json({
          items: [{ id: libraryId, name: 'Main library' }],
          nextCursor: null,
        });
      }
      if (url.startsWith(`/api/v1/libraries/${libraryId}/scenes?`)) {
        if (scenesFail) return Response.json({ message: 'unavailable' }, { status: 503 });
        return Response.json({ items: [], nextCursor: null, total: 0 });
      }
      return new Response(null, { status: 404 });
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(
      <QueryClientProvider client={client}>
        <SettingsProvider>
          <SurfaceProvider>
            <TanStackRouterTestProvider initialEntries={['/scenes']}>
              <CanonicalScenes />
            </TanStackRouterTestProvider>
          </SurfaceProvider>
        </SettingsProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText('The catalog could not be loaded.')).toBeInTheDocument();
    expect(screen.queryByText('No canonical scenes match this view.')).not.toBeInTheDocument();

    scenesFail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));

    expect(await screen.findByText('No canonical scenes match this view.')).toBeInTheDocument();
    expect(screen.queryByText('The catalog could not be loaded.')).not.toBeInTheDocument();
  });
});
