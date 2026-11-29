import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import SaveSearchButton from '../SaveSearchButton';
import { VelvetSdkError } from '../../platform/velvet/velvetSdkError';

vi.mock('../../platform/velvet/savedSearchesSdk', () => ({
  savedSearchesAvailable: async () => true,
  listSavedSearches: async () => [],
  putSavedSearch: async () => {
    throw new VelvetSdkError(
      'The account already holds as many of these as it can.',
      'saved_search_limit_reached',
      { status: 409, method: 'PUT' },
      { category: 'saved_searches', limit: 100 }
    );
  },
  deleteSavedSearch: async () => undefined,
  newSavedSearchId: () => 'search-101',
}));
vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  Link: ({ children }: { children: React.ReactNode }) => <a href="/collection">{children}</a>,
}));

describe('SaveSearchButton', () => {
  it('says when the account already holds as many saved searches as it can', async () => {
    render(
      <QueryClientProvider
        client={
          new QueryClient({
            defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
          })
        }
      >
        <I18nProvider i18n={i18n}>
          <SaveSearchButton page="scenes" search={{}} settings={{}} />
        </I18nProvider>
      </QueryClientProvider>
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Save search' }));
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect((await screen.findByRole('alert')).textContent).toBe(
      'You already have 100 saved searches, the most an account can keep. Delete one in My Collection to save this one.'
    );
  });
});
