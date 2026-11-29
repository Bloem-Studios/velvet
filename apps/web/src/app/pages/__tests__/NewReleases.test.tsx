import React from 'react';
import { i18n } from '@lingui/core';
import { I18nProvider } from '@lingui/react';
import { QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import NewReleases from '../NewReleases';
import { queryClient } from '../../../platform/query/client';
import { resetUserDataHome } from '../../../modules/user-data/userDataHome';
import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import type {
  ReleaseFollowing,
  ReleaseFollowingRequest,
} from '../../../platform/velvet/releaseFollowingSdk';

const user = { id: 'release-reader', sub: 'release-reader', issuer: 'https://auth.test' };
import { observeOfflineAccount } from '../../../modules/user-data/accountState';
import { accountSubject } from '../../../platform/query/accountSubject';
vi.mock('../../context/SessionAuthProvider', () => ({ useSessionAuth: () => ({ user }) }));

beforeEach(() => {
  observeOfflineAccount(accountSubject(user));
  queryClient.clear();
  localStorage.clear();
  resetUserDataHome();
  vi.stubGlobal('crypto', webcrypto);
});
afterEach(() => {
  queryClient.clear();
  vi.unstubAllGlobals();
});

function renderReleases(document: ReleaseFollowing) {
  const writes: ReleaseFollowingRequest[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const request =
        input instanceof Request
          ? input
          : new Request(new URL(String(input), location.origin), init);
      const path = new URL(request.url).pathname;
      if (path === '/auth/user') return Response.json({ authenticated: true, user });
      if (path === '/api/v1/system/info')
        return Response.json({ userData: { enabled: true, available: true } });
      // The account's clear generations: release following's is 2.
      if (path === '/api/v1/user-data')
        return Response.json({ clearGenerations: { release_following: 2 } });
      if (path === '/api/v1/account/release-following') {
        if (request.method === 'PUT') {
          const command: ReleaseFollowingRequest = await request.json();
          const generation = new URL(request.url).searchParams.get('clearGeneration');
          if (command.operation !== 'erase' && generation !== '2')
            return Response.json(
              { error: { code: 'clear_generation_required', message: 'Missing.' } },
              { status: 428 }
            );
          writes.push(command);
          if (command.operation === 'state') {
            const item = document.items.find((entry) => entry.externalId === command.externalId);
            if (item && command.state) item.state = command.state;
          }
        }
        return Response.json(document);
      }
      throw new Error('Unexpected request ' + path);
    })
  );
  render(
    <I18nProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <TanStackRouterTestProvider renderDirect>
          <NewReleases />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
  return writes;
}

it('keeps release browsing in collection navigation and offers one next step when empty', async () => {
  renderReleases({ follows: [], items: [] });
  expect(await screen.findByRole('heading', { name: 'No releases yet' })).toBeVisible();
  const navigation = screen.getByRole('navigation', { name: 'My Collection' });
  expect(within(navigation).getByRole('link', { name: 'Collection' })).toHaveAttribute(
    'href',
    '/collection'
  );
  expect(within(navigation).getByRole('link', { name: 'New releases' })).toHaveAttribute(
    'aria-current',
    'page'
  );
  expect(within(navigation).getByRole('link', { name: 'Lists' })).toHaveAttribute(
    'href',
    '/playlists'
  );
  expect(screen.getByRole('link', { name: 'Browse performers' })).toHaveAttribute(
    'href',
    '/performers'
  );
  expect(screen.queryByText('Following (0)')).not.toBeInTheDocument();
});

it('filters releases, retains source and library links, and saves choices through Core', async () => {
  const writes = renderReleases({
    follows: [
      {
        id: 'follow-1',
        libraryId: 'library-1',
        performerId: 'performer-1',
        name: 'A performer',
        sourceActorId: 'Actor1',
        createdAt: '2026-10-01T00:00:00Z',
        nextCheckAt: '2026-10-25T00:00:00Z',
        status: 'ok',
      },
    ],
    items: [
      {
        externalId: 'Video1',
        code: 'ABC-001',
        title: 'A new release',
        date: '2026-10-24',
        sceneId: 'scene-1',
        followIds: ['follow-1'],
        state: 'new',
        discoveredAt: '2026-10-24T00:00:00Z',
      },
      {
        externalId: 'Video2',
        code: 'ABC-002',
        title: 'A wanted release',
        date: '2026-10-23',
        followIds: ['follow-1'],
        state: 'wanted',
        discoveredAt: '2026-10-24T00:00:00Z',
      },
    ],
  });
  expect(await screen.findByRole('heading', { name: 'A new release' })).toBeVisible();
  expect(screen.getByRole('link', { name: 'In your library' })).toHaveAttribute(
    'href',
    '/scene/scene-1'
  );
  expect(screen.getByRole('link', { name: 'View on JavDB' })).toHaveAttribute(
    'href',
    'https://javdb.com/v/Video1'
  );
  fireEvent.click(screen.getByRole('button', { name: 'Wanted', exact: true }));
  expect(screen.getByRole('heading', { name: 'A wanted release' })).toBeVisible();
  expect(screen.queryByRole('heading', { name: 'A new release' })).not.toBeInTheDocument();
  fireEvent.change(screen.getByRole('combobox', { name: 'Release choice for ABC-002' }), {
    target: { value: 'new' },
  });
  await waitFor(() =>
    expect(writes).toContainEqual({ operation: 'state', externalId: 'Video2', state: 'new' })
  );
  await waitFor(() =>
    expect(screen.queryByRole('heading', { name: 'A wanted release' })).not.toBeInTheDocument()
  );
  fireEvent.click(screen.getByRole('button', { name: 'New', exact: true }));
  expect(await screen.findByRole('heading', { name: 'A wanted release' })).toBeVisible();
  const following = screen.getByText('Following (1)').closest('details');
  expect(following).not.toHaveAttribute('open');
  fireEvent.click(screen.getByText('Following (1)'));
  expect(screen.getByRole('button', { name: 'Stop following A performer' })).toBeVisible();
});
