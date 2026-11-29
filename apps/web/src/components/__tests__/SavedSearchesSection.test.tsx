import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { observeOfflineAccount, retireOfflineAccount } from '../../modules/user-data/accountState';
import SavedSearchesSection from '../SavedSearchesSection';
import { useAccountSavedSearches } from '../../platform/query/savedSearchQueryOptions';
import type { SavedSearch, SavedSearchInput } from '../../platform/velvet/savedSearchesSdk';

function AccountSavedSearchesSection() {
  return <SavedSearchesSection collection={useAccountSavedSearches()} />;
}

const server = vi.hoisted(() => ({
  available: true,
  failList: false,
  stored: [] as SavedSearch[],
  puts: [] as Array<{ id: string; body: SavedSearchInput }>,
  deletes: [] as string[],
}));
vi.mock('../../platform/velvet/savedSearchesSdk', () => ({
  savedSearchesAvailable: async () => server.available,
  listSavedSearches: async () => {
    if (server.failList) throw new Error('unavailable');
    return server.stored;
  },
  putSavedSearch: async (id: string, body: SavedSearchInput) => {
    server.puts.push({ id, body });
    const stored = server.stored.find((item) => item.id === id)!;
    const updated = {
      ...stored,
      ...body,
      query: body.query ?? '',
      filters: body.filters ?? {},
    } as SavedSearch;
    server.stored = server.stored.map((item) => (item.id === id ? updated : item));
    return updated;
  },
  deleteSavedSearch: async (id: string) => {
    server.deletes.push(id);
    server.stored = server.stored.filter((item) => item.id !== id);
  },
  newSavedSearchId: () => 'new-id',
}));

const navigate = vi.fn();
vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  useNavigate: () => navigate,
}));
const settings = vi.hoisted(() => ({
  setContentCategory: vi.fn(),
  setVRFilter: vi.fn(),
  setWatchedSceneVisibility: vi.fn(),
}));
vi.mock('../../app/context/SettingsProvider', () => ({ useSettings: () => settings }));

const search = (overrides: Partial<SavedSearch>): SavedSearch => ({
  id: 'search-1',
  name: 'Girls VR, newest',
  page: 'scenes',
  query: 'beach',
  filters: {
    contentCategory: 'gay',
    vrFilter: 'vr-only',
    watchedSceneVisibility: 'hide',
    tags: 't1,t2',
  },
  createdAt: '2026-11-18T12:00:00Z',
  updatedAt: '2026-11-18T12:00:00Z',
  ...overrides,
});

const renderSection = () =>
  render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
        })
      }
    >
      <I18nProvider i18n={i18n}>
        <AccountSavedSearchesSection />
      </I18nProvider>
    </QueryClientProvider>
  );

describe('SavedSearchesSection', () => {
  beforeEach(() => {
    // Saved clips and searches are read for a signed-in account (see accountQueries).
    observeOfflineAccount('oidc\0https://auth.test\0viewer', 'v'.repeat(64));
    Object.assign(server, { available: true, failList: false, stored: [], puts: [], deletes: [] });
    navigate.mockReset();
    Object.values(settings).forEach((setter) => setter.mockReset());
  });

  afterEach(() => retireOfflineAccount());

  it('is absent when the server does not store saved searches', async () => {
    server.available = false;
    const { container } = renderSection();
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(container).toBeEmptyDOMElement();
  });

  it('lists the newest first and says how to add one when there are none', async () => {
    renderSection();
    expect(
      await screen.findByText('Use Save search on Scenes or Performers to keep a search here.')
    ).toBeTruthy();
  });

  it('opens a saved search: applies the settings its page reads, then goes to the page', async () => {
    server.stored = [
      search({}),
      search({
        id: 'search-2',
        name: 'Performers B',
        page: 'performers',
        query: '',
        filters: { letter: 'B' },
        createdAt: '2026-11-18T13:00:00Z',
      }),
    ];
    renderSection();
    const rows = await screen.findAllByRole('listitem');
    expect(
      rows.map((row) => within(row).getByRole('button', { name: /^Open / }).textContent)
    ).toEqual(['Performers BPerformers', 'Girls VR, newestScenes']);
    fireEvent.click(screen.getByRole('button', { name: 'Open Girls VR, newest' }));
    expect(settings.setContentCategory).toHaveBeenCalledWith('gay');
    expect(settings.setVRFilter).toHaveBeenCalledWith('vr-only');
    expect(settings.setWatchedSceneVisibility).toHaveBeenCalledWith('hide');
    expect(navigate).toHaveBeenCalledWith({ to: '/scenes', search: { q: 'beach', tags: 't1,t2' } });
    fireEvent.click(screen.getByRole('button', { name: 'Open Performers B' }));
    expect(navigate).toHaveBeenLastCalledWith({ to: '/performers', search: { letter: 'B' } });
    expect(settings.setVRFilter).toHaveBeenCalledTimes(1);
  });

  it('renames by storing the same search under its ID with the new name', async () => {
    server.stored = [search({})];
    renderSection();
    fireEvent.click(await screen.findByRole('button', { name: 'Rename Girls VR, newest' }));
    const input = screen.getByLabelText('Name of Girls VR, newest');
    fireEvent.change(input, { target: { value: '  Beach VR  ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save name' }));
    expect(await screen.findByRole('button', { name: 'Open Beach VR' })).toBeTruthy();
    expect(server.puts).toEqual([
      {
        id: 'search-1',
        body: { name: 'Beach VR', page: 'scenes', query: 'beach', filters: search({}).filters },
      },
    ]);
  });

  it('deletes only after confirming', async () => {
    server.stored = [search({})];
    renderSection();
    fireEvent.click(await screen.findByRole('button', { name: 'Delete Girls VR, newest' }));
    expect(screen.getByText('Delete this saved search?')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Keep' }));
    expect(server.deletes).toEqual([]);
    fireEvent.click(screen.getByRole('button', { name: 'Delete Girls VR, newest' }));
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(server.deletes).toEqual(['search-1']));
    expect(
      await screen.findByText('Use Save search on Scenes or Performers to keep a search here.')
    ).toBeTruthy();
  });

  it('says when saved searches could not be loaded', async () => {
    server.failList = true;
    renderSection();
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Saved searches could not be loaded. Try refreshing.'
    );
  });
});
