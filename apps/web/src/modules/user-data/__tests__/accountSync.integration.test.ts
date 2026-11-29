import { webcrypto } from 'node:crypto';
import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { IDBFactory } from 'fake-indexeddb';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EffectiveClientPolicy } from '../../../platform/velvet/generated';

const policy: EffectiveClientPolicy = {
  version: 'v1',
  environment: 'production',
  revision: 1,
  expiresAt: '2100-01-01T00:00:00Z',
  cacheTtlSeconds: 30,
  appliedScopes: [],
  rules: {
    imagesAllowed: true,
    galleriesAllowed: true,
    originalMediaAllowed: true,
    downloadsAllowed: true,
    offlineStorageAllowed: true,
    castingAllowed: false,
    externalPlaybackAllowed: false,
    immersivePlaybackAllowed: false,
    passthroughAllowed: false,
    mixedRealityAllowed: false,
    spatialSensingAllowed: false,
    interactiveDevicesAllowed: false,
    maxDownloadItems: 10,
    maxDownloadBytes: 1000000,
    downloadRetentionHours: 1,
    maxPlaybackWidth: 1920,
    maxPlaybackHeight: 1080,
    maxPlaybackBitrate: 10000000,
    allowedRenditionClasses: ['stream', 'original', 'offline'],
  },
};
// Core reports the account's clear generations in every account-sync answer.
const GENERATIONS = Object.fromEntries(
  [
    'resume',
    'scene_favorites',
    'entity_favorites.performers',
    'entity_favorites.studios',
    'entity_favorites.tags',
    'playlists',
    'history',
    'settings',
    'recommendation_feedback',
    'release_following',
  ].map((key) => [key, 0])
);
const revision = (digit: string) => `v1:${'a'.repeat(32)}:${digit.repeat(64)}`;
let sync: typeof import('../accountSync');
let online: boolean;
let remote: Record<string, unknown>;
let writes: Record<string, unknown>[];
let respondToRead: (() => Promise<Response>) | undefined;
let respondToWrite: ((input: Record<string, unknown>) => Promise<Response>) | undefined;
const bind = (subject = 'oidc\0issuer\0alice') => {
  // With the account pin the gateway serves on /auth/user.
  sync.observeOfflineAccount(subject, 'a'.repeat(64));
  sync.observeOfflinePolicy(policy, subject);
  sync.observeOfflineUserData({ available: true, enabled: true, syncAvailable: true }, subject);
};
describe('browser collections using the canonical durable SDK', () => {
  beforeEach(async () => {
    vi.resetModules();
    localStorage.clear();
    vi.stubGlobal('indexedDB', new IDBFactory());
    vi.stubGlobal('crypto', webcrypto);
    online = true;
    remote = { theme: 'light' };
    writes = [];
    respondToWrite = undefined;
    respondToRead = undefined;
    vi.stubGlobal(
      'fetch',
      vi.fn(async (request: Request) => {
        if (!online) throw new TypeError('offline');
        const input = JSON.parse(await request.text());
        if (new URL(request.url).pathname.endsWith('/account-sync/read'))
          return respondToRead
            ? respondToRead()
            : new Response(
                JSON.stringify({
                  status: 'read',
                  clearGenerations: GENERATIONS,
                  revision: revision('1'),
                  value: { value: remote, updatedAt: '2026-01-01T00:00:00Z' },
                })
              );
        expect(new URL(request.url).pathname).toBe('/api/v1/account-sync/apply');
        writes.push(input);
        if (respondToWrite) return respondToWrite(input);
        remote = input.value.value;
        return new Response(
          JSON.stringify({
            status: 'applied',
            clearGenerations: GENERATIONS,
            revision: revision('2'),
          })
        );
      })
    );
    sync = await import('../accountSync');
    bind();
  });
  afterEach(async () => {
    sync.retireOfflineAccount();
    await sync.finishOfflineAccountRetirement();
    vi.unstubAllGlobals();
  });
  it('restores offline settings intent after reload and sends it only for its original server account', async () => {
    expect(await sync.readAccountSetting('preferences')).toEqual({ theme: 'light' });
    online = false;
    await sync.saveAccountSetting('preferences', { theme: 'dark' });
    expect(await sync.readAccountSetting('preferences')).toEqual({ theme: 'dark' });
    const [pending] = await sync.accountSyncEntries();
    expect(pending.state).toBe('pending');
    // A page reload keeps the sign-in generation and durable IDB state. It does
    // not invoke sign-out or clear the journal, and does not need a capability read.
    vi.resetModules();
    sync = await import('../accountSync');
    bind();
    expect(await sync.readAccountSetting('preferences')).toEqual({ theme: 'dark' });
    online = true;
    let finishRead: ((response: Response) => void) | undefined;
    respondToRead = () =>
      new Promise((resolve) => {
        finishRead = resolve;
      });
    const passive = sync.readAccountSetting('preferences');
    const superseded = expect(passive).rejects.toBeInstanceOf(Error);
    await vi.waitFor(() => expect(finishRead).toBeDefined());
    await sync.recoverAccountSync(pending.id, 'retry');
    finishRead!(
      new Response(
        JSON.stringify({
          status: 'read',
          clearGenerations: GENERATIONS,
          revision: revision('1'),
          value: { value: { theme: 'light' }, updatedAt: '2026-01-01T00:00:00Z' },
        })
      )
    );
    await superseded;
    respondToRead = undefined;
    expect(await sync.readAccountSetting('preferences')).toEqual({ theme: 'dark' });
    expect(writes).toHaveLength(1);
    expect(writes[0]).toMatchObject({
      operationId: pending.id,
      expectedRevision: revision('1'),
      value: { value: { theme: 'dark' } },
    });
    expect(await sync.accountSyncEntries()).toEqual([]);
    bind('oidc\0issuer\0bob');
    expect(await sync.accountSyncEntries()).toEqual([]);
  });
  it('keeps real playlist edits reachable after an offline page reload without creating a browser copy', async () => {
    const original = {
      id: 'watch-list',
      name: 'Before',
      description: null,
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
      items: [],
    };
    const summary = { ...original, itemCount: 0 };
    const pin = 'a'.repeat(64);
    const headers = { 'Velvet-Account': pin };
    vi.stubGlobal(
      'fetch',
      vi.fn(async (request: Request) => {
        if (!online) throw new TypeError('offline');
        const path = new URL(
          typeof request === 'string' ? request : request.url,
          window.location.origin
        ).pathname;
        if (path === '/auth/user')
          return new Response(
            JSON.stringify({
              authenticated: true,
              user: {
                id: 'alice',
                email: 'qa@example.test',
                name: 'QA',
                issuer: 'issuer',
                accountPin: pin,
              },
            })
          );
        if (path === '/api/v1/system/info')
          return new Response(
            JSON.stringify({ userData: { enabled: true, available: true, syncAvailable: true } })
          );
        if (path === '/api/v1/playlists')
          return new Response(JSON.stringify({ items: [summary] }), { headers });
        if (path === '/api/v1/playlists/watch-list')
          return new Response(JSON.stringify(original), { headers });
        if (path === '/api/v1/account-sync/read')
          return new Response(
            JSON.stringify({
              status: 'read',
              clearGenerations: GENERATIONS,
              revision: revision('1'),
              value: original,
            })
          );
        if (path === '/api/v1/account-sync/apply') return new Response(null, { status: 503 });
        throw new Error('Unexpected account/capability probe: ' + path);
      })
    );
    const { queryClient: sharedClient } = await import('../../../platform/query/client');
    const { queryKeys } = await import('../../../platform/query/keys');
    sharedClient.setQueryData(queryKeys.session(), {
      id: 'alice',
      email: 'qa@example.test',
      name: 'QA',
      issuer: 'issuer',
      accountPin: pin,
    });
    const { QueryClient } = await import('@tanstack/react-query');
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let playlists = await import('../../../platform/query/playlistQueryOptions');
    expect((await client.fetchQuery(playlists.playlistQueryOptions('watch-list'))).name).toBe(
      'Before'
    );
    expect(
      (await client.fetchQuery(playlists.playlistsQueryOptions())).map((row) => row.name)
    ).toEqual(['Before']);
    online = false;
    await playlists.updatePlaylist('watch-list', { name: 'After', description: null });
    const [pending] = await sync.accountSyncEntries();
    expect(pending).toMatchObject({
      target: { kind: 'playlist', id: 'watch-list' },
      value: { name: 'After', items: [] },
      state: 'pending',
    });
    client.clear();
    vi.resetModules();
    sync = await import('../accountSync');
    bind();
    playlists = await import('../../../platform/query/playlistQueryOptions');
    expect((await client.fetchQuery(playlists.playlistQueryOptions('watch-list'))).name).toBe(
      'After'
    );
    expect(
      (await client.fetchQuery(playlists.playlistsQueryOptions())).map((row) => row.name)
    ).toEqual(['After']);
    expect(
      Object.keys(localStorage).filter((key) => key.startsWith('velvet.userData.playlists'))
    ).toEqual([]);
    client.clear();
    sharedClient.clear();
  });
  it('keeps an Unavailable Entry of a synchronized list in place and sends it back by id alone', async () => {
    const original = {
      id: 'watch-list',
      name: 'Before',
      description: null,
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
      items: [{ id: 'hidden-item', addedAt: '2026-01-01T00:00:00Z', unavailable: true }],
    };
    vi.stubGlobal(
      'fetch',
      vi.fn(async (request: Request) => {
        const path = new URL(
          typeof request === 'string' ? request : request.url,
          window.location.origin
        ).pathname;
        if (path === '/auth/user')
          return new Response(
            JSON.stringify({
              authenticated: true,
              user: { id: 'alice', email: 'qa@example.test', name: 'QA', issuer: 'issuer' },
            })
          );
        if (path === '/api/v1/system/info')
          return new Response(
            JSON.stringify({ userData: { enabled: true, available: true, syncAvailable: true } })
          );
        if (path === '/api/v1/account-sync/read')
          return new Response(
            JSON.stringify({
              status: 'read',
              clearGenerations: GENERATIONS,
              revision: revision('1'),
              value: original,
            })
          );
        if (path === '/api/v1/account-sync/apply') return new Response(null, { status: 503 });
        throw new Error('Unexpected account/capability probe: ' + path);
      })
    );
    const { queryClient: sharedClient } = await import('../../../platform/query/client');
    const { queryKeys } = await import('../../../platform/query/keys');
    sharedClient.setQueryData(queryKeys.session(), {
      id: 'alice',
      email: 'qa@example.test',
      name: 'QA',
      issuer: 'issuer',
    });
    const { QueryClient } = await import('@tanstack/react-query');
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const playlists = await import('../../../platform/query/playlistQueryOptions');
    const detail = await client.fetchQuery(playlists.playlistQueryOptions('watch-list'));
    expect(detail.items).toHaveLength(1);
    expect(detail.items[0]).toMatchObject({ id: 'hidden-item', unavailable: true });
    expect(detail.items[0].sceneId).toBeUndefined();
    await playlists.updatePlaylist('watch-list', { name: 'After', description: null });
    const [pending] = await sync.accountSyncEntries();
    expect(pending?.value).toMatchObject({ name: 'After', items: [{ id: 'hidden-item' }] });
    expect((pending?.value as { items: object[] }).items[0]).not.toHaveProperty('sceneId');
    client.clear();
    sharedClient.clear();
  });
  it('queues the real display-settings UI write offline without importing browser-only settings or probing capability', async () => {
    remote = { thumbnailSize: 'small', updatedAt: Date.now() };
    localStorage.setItem('videoPreviewEnabled', 'false');
    const display = await import('../../../utils/visualSettings');
    await sync.readAccountSetting('visual');
    online = false;
    await display.saveVisualSettings({ thumbnailSize: 'large' });
    const [pending] = await sync.accountSyncEntries();
    // Only the changed field is sent over the server's document; nothing is imported.
    expect(pending?.value).toEqual({
      value: { thumbnailSize: 'large', updatedAt: expect.any(Number) },
    });
    expect(localStorage.getItem('videoPreviewEnabled')).toBe('false');
    expect(writes).toEqual([]);
  });
  it('keeps a conflict visible until chosen and rejects a late write after account retirement', async () => {
    await sync.readAccountSetting('preferences');
    respondToWrite = async () =>
      new Response(
        JSON.stringify({
          status: 'conflict',
          clearGenerations: GENERATIONS,
          revision: revision('3'),
          value: { value: { theme: 'server' }, updatedAt: '2026-01-02T00:00:00Z' },
        })
      );
    await sync.saveAccountSetting('preferences', { theme: 'device' });
    const [conflict] = await sync.accountSyncEntries();
    expect(conflict.state).toBe('conflict');
    const { default: AccountSyncSettings } =
      await import('../../../components/settings/AccountSyncSettings');
    const view = render(React.createElement(AccountSyncSettings));
    fireEvent.click(await screen.findByRole('button', { name: 'Use server version' }));
    await waitFor(() =>
      expect(screen.getByText('No pending settings changes.')).toBeInTheDocument()
    );
    view.unmount();
    expect(await sync.accountSyncEntries()).toEqual([]);
    let finish: ((response: Response) => void) | undefined;
    respondToWrite = () =>
      new Promise((resolve) => {
        finish = resolve;
      });
    const saving = sync.saveAccountSetting('preferences', { theme: 'late' });
    const rejected = expect(saving).rejects.toBeInstanceOf(Error);
    await vi.waitFor(() => expect(finish).toBeDefined());
    sync.retireOfflineAccount();
    finish!(
      new Response(
        JSON.stringify({
          status: 'applied',
          clearGenerations: GENERATIONS,
          revision: revision('4'),
        })
      )
    );
    await rejected;
    await sync.finishOfflineAccountRetirement();
    bind();
    expect(await sync.accountSyncEntries()).toEqual([]);
    // Only the new sign-in generation (and the account's clear generations, which are not user
    // data and outlive a sign-in).
    expect(
      Object.keys(localStorage).filter((key) => !key.startsWith('velvetClearGenerations'))
    ).toHaveLength(1);
  });
  it('keeps a PIN-locked device off when Use server version brings personalization on', async () => {
    const prefs = await import('../../../utils/userPreferences');
    // This device never learned that no PIN is required and was never unlocked for the account:
    // it is locked (fail closed).
    remote = { recommendationMode: 'off' };
    await prefs.loadPreferencesFromCore();
    expect(prefs.getUserPreferences().recommendationMode).toBe('off');

    // Another device turned personalization on while this one saved a change of its own.
    respondToWrite = async () => {
      remote = { recommendationMode: 'account', analyticsOptIn: false };
      return new Response(
        JSON.stringify({
          status: 'conflict',
          clearGenerations: GENERATIONS,
          revision: revision('3'),
          value: { value: remote, updatedAt: '2026-01-02T00:00:00Z' },
        })
      );
    };
    await sync.saveAccountSetting('preferences', {
      recommendationMode: 'off',
      analyticsOptIn: true,
    });
    const { default: AccountSyncSettings } =
      await import('../../../components/settings/AccountSyncSettings');
    const view = render(React.createElement(AccountSyncSettings));
    fireEvent.click(await screen.findByRole('button', { name: 'Use server version' }));
    await waitFor(() =>
      expect(screen.getByText('No pending settings changes.')).toBeInTheDocument()
    );
    view.unmount();
    respondToWrite = undefined;
    const writesBefore = writes.length;

    await prefs.loadPreferencesFromCore();

    // This device stays off; the account keeps the server's "on", never overwritten with "off".
    expect(prefs.getUserPreferences().recommendationMode).toBe('off');
    expect(remote).toMatchObject({ recommendationMode: 'account' });
    expect(writes.slice(writesBefore)).toEqual([]);
  });
});
