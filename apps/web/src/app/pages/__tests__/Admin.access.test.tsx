import React from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import Admin from '../Admin';

let mockIsLoading = true;
let mockUser: Record<string, unknown> | null = null;

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: mockUser, isLoading: mockIsLoading }),
}));

vi.mock('../admin/LibrarySourcesAdmin', () => ({
  default: () => <div>Library administration</div>,
}));

vi.mock('../admin/CatalogEntitiesAdmin', () => ({
  default: () => <div>Catalog administration</div>,
}));

describe('Admin access resolution', () => {
  beforeEach(() => {
    mockIsLoading = true;
    mockUser = null;
  });

  it('keeps a neutral loading state while the session is unresolved', async () => {
    render(
      <TanStackRouterTestProvider initialEntries={['/admin']}>
        <Admin />
      </TanStackRouterTestProvider>
    );

    expect(await screen.findByText('Loading administration…')).toBeTruthy();
    expect(screen.queryByText('Administrator access required')).toBeNull();
  });

  // Client policy and People Identification live only under Administration, which a
  // signed-in account without administrator access never sees: it is sent Home, with neither
  // entry. (Settings shows neither to anyone: Settings.test.tsx.) Under a second.
  it('shows a non-administrator neither Client policy nor People Identification', async () => {
    mockIsLoading = false;
    mockUser = { id: 'viewer', profile: { roles: ['user'] } };
    render(
      <TanStackRouterTestProvider initialEntries={['/admin#client-policy']}>
        <Admin />
      </TanStackRouterTestProvider>
    );

    await waitFor(() => expect(screen.queryByText('Loading administration…')).toBeNull());
    expect(screen.queryByRole('navigation', { name: 'Administration' })).toBeNull();
    expect(screen.queryByRole('link', { name: 'Client policy' })).toBeNull();
    expect(screen.queryByRole('link', { name: 'People Identification' })).toBeNull();
    expect(screen.queryByRole('heading', { name: 'Client policy' })).toBeNull();
  });
});
