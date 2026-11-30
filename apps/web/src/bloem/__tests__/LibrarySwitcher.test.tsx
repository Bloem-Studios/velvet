import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const listVelvetLibraries = vi.fn();
vi.mock('../../platform/velvet/canonicalScenesSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../platform/velvet/canonicalScenesSdk')>()),
  listVelvetLibraries: (...args: unknown[]) => listVelvetLibraries(...args),
}));

import LibrarySwitcher from '../LibrarySwitcher';
import { getCurrentLibraryId, reloadCurrentLibraryFromStorage } from '../currentLibrary';
import { queryKeys } from '../../platform/query/keys';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import { useSearch } from '@tanstack/react-router';

const library = (id: string, name: string) => ({ id, name, createdAt: '', updatedAt: '' });

describe('LibrarySwitcher', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    cleanup();
    client.clear();
    listVelvetLibraries.mockReset();
  });

  const renderSwitcher = () =>
    render(
      <QueryClientProvider client={client}>
        <TanStackRouterTestProvider>
          <LibrarySwitcher />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    );

  it('test_switcher_hidden_with_one_library', async () => {
    listVelvetLibraries.mockResolvedValue([library('main', 'Main')]);
    const { container } = renderSwitcher();
    await waitFor(() => expect(listVelvetLibraries).toHaveBeenCalled());
    await waitFor(() => expect(client.getQueryData(queryKeys.libraries())).toBeTruthy());
    expect(screen.queryByRole('button', { name: /library/i })).toBeNull();
    expect(container.textContent).toBe('');
  });

  it('test_switcher_lists_libraries_in_api_order_and_switches', async () => {
    // API order, not alphabetical.
    listVelvetLibraries.mockResolvedValue([
      library('main', 'Main'),
      library('vr', 'VR'),
      library('archive', 'Archive'),
    ]);
    // Reads that take their library from the current library, not from their key.
    const legacyScenesKey = queryKeys.scenes({ sort: 'date' });
    const legacyPerformersKey = queryKeys.performers({ sort: 'name' });
    const accountKey = queryKeys.session();
    client.setQueryData(legacyScenesKey, { scenes: [] });
    client.setQueryData(legacyPerformersKey, { performers: [] });
    client.setQueryData(accountKey, { authenticated: true });

    renderSwitcher();
    const button = await screen.findByRole('button', { name: 'Library: Main' });
    fireEvent.click(button);

    const options = screen.getAllByRole('option');
    expect(options.map((option) => option.textContent)).toEqual(['Main', 'VR', 'Archive']);
    expect(options[0].getAttribute('aria-selected')).toBe('true');

    fireEvent.click(screen.getByRole('option', { name: 'VR' }));

    // The switch waits (briefly) for the new library's client policy.
    await waitFor(() => expect(getCurrentLibraryId()).toBe('vr'));
    expect(localStorage.getItem('bloem.currentLibraryId')).toBe('vr');
    await screen.findByRole('button', { name: 'Library: VR' });
    expect(screen.queryByRole('listbox')).toBeNull();
    expect(client.getQueryState(legacyScenesKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(legacyPerformersKey)?.isInvalidated).toBe(true);
    // Account-wide reads are left alone.
    expect(client.getQueryState(accountKey)?.isInvalidated).toBe(false);
  });

  it('moves a view that names its library in the address along with the switch', async () => {
    listVelvetLibraries.mockResolvedValue([library('main', 'Main'), library('vr', 'VR')]);
    const AddressLibrary = () => {
      const search = useSearch({ strict: false }) as Record<string, unknown>;
      return <output aria-label="address library">{String(search.library ?? '')}</output>;
    };
    render(
      <QueryClientProvider client={client}>
        <TanStackRouterTestProvider initialEntries={['/scenes?library=main']}>
          <LibrarySwitcher />
          <AddressLibrary />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    );

    fireEvent.click(await screen.findByRole('button', { name: 'Library: Main' }));
    fireEvent.click(screen.getByRole('option', { name: 'VR' }));

    await waitFor(() =>
      expect(screen.getByRole('status', { name: 'address library' }).textContent).toBe('vr')
    );
    expect(getCurrentLibraryId()).toBe('vr');
  });
});
