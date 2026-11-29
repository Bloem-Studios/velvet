import React from 'react';
import { webcrypto } from 'node:crypto';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  observeOfflineAccount,
  retireOfflineAccount,
} from '../../../modules/user-data/accountState';
import { useAccountClips } from '../clipQueryOptions';
import { useAccountSavedSearches } from '../savedSearchQueryOptions';
import { queryClient as appQueryClient } from '../client';

// Saved clips and saved searches are cached per account and epoch: after
// another account is adopted in this tab, its lists never show the earlier account's items, not
// even for a render, and the earlier account's cached lists are dropped.

const pins = { alice: 'a'.repeat(64), bob: 'b'.repeat(64) };
type Name = keyof typeof pins;
const subjectOf = (name: Name) => `oidc\0https://auth.test\0${name}`;
let cookie: Name;

const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
  const request = input instanceof Request ? input : new Request(String(input), init);
  const url = new URL(request.url);
  const headers = { 'Velvet-Account': pins[cookie] };
  if (url.pathname === '/api/v1/system/info')
    return Response.json({
      userData: {
        available: true,
        enabled: true,
        clipsAvailable: true,
        savedSearchesAvailable: true,
      },
    });
  const at = '2026-11-19T12:00:00Z';
  if (url.pathname === '/api/v1/clips')
    return Response.json(
      {
        items: [
          {
            id: `${cookie}-clip`,
            sceneId: 'scene-1',
            startMs: 0,
            endMs: 1000,
            name: `${cookie}'s clip`,
            createdAt: at,
            updatedAt: at,
          },
        ],
      },
      { headers }
    );
  if (url.pathname === '/api/v1/saved-searches')
    return Response.json(
      {
        items: [
          {
            id: `${cookie}-search`,
            name: `${cookie}'s search`,
            page: 'scenes',
            query: '',
            filters: {},
            createdAt: at,
            updatedAt: at,
          },
        ],
      },
      { headers }
    );
  throw new Error(`Unexpected ${request.method} ${url.pathname}`);
};

const lists = [
  ['clips', () => useAccountClips().query, ['clips', 'list']],
  ['saved searches', () => useAccountSavedSearches().query, ['saved-searches', 'list']],
] as const;

describe.each(lists)('the %s list across an account switch', (_name, useList, listRoot) => {
  let client: QueryClient;

  beforeEach(() => {
    vi.stubGlobal('crypto', webcrypto);
    vi.stubGlobal('fetch', vi.fn(fakeFetch));
    localStorage.clear();
    appQueryClient.clear();
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    cookie = 'alice';
    observeOfflineAccount(subjectOf('alice'), pins.alice);
  });

  afterEach(() => {
    retireOfflineAccount();
    appQueryClient.clear();
    vi.unstubAllGlobals();
  });

  it("never shows the earlier account's items to the next one", async () => {
    const seen: string[][] = [];
    const { result } = renderHook(
      () => {
        const query = useList();
        seen.push(((query.data ?? []) as Array<{ name: string }>).map((item) => item.name));
        return query;
      },
      {
        wrapper: ({ children }: { children: React.ReactNode }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      }
    );
    await waitFor(() => expect(result.current.data).toHaveLength(1));
    expect((result.current.data as Array<{ name: string }>)[0].name).toMatch(/^alice's/);

    seen.length = 0;
    act(() => {
      cookie = 'bob';
      observeOfflineAccount(subjectOf('bob'), pins.bob);
    });
    await waitFor(() =>
      expect((result.current.data as Array<{ name: string }> | undefined)?.[0]?.name).toMatch(
        /^bob's/
      )
    );
    // Not one render after the switch showed Alice's items.
    expect(seen.flat().some((name) => name.startsWith('alice'))).toBe(false);
    // Alice's cached list is gone, and only Bob's remains.
    const cached = client
      .getQueryCache()
      .findAll({ queryKey: [...listRoot] })
      .map((query) => query.queryKey[2]);
    expect(cached).toEqual([subjectOf('bob')]);
  });

  it("drops the account's lists when it signs out", async () => {
    const { result } = renderHook(() => useList(), {
      wrapper: ({ children }: { children: React.ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    });
    await waitFor(() => expect(result.current.data).toHaveLength(1));
    act(() => retireOfflineAccount());
    expect(result.current.data).toBeUndefined();
    // Only the signed-out page's empty, unread list remains: Alice's is gone.
    const cached = client.getQueryCache().findAll({ queryKey: [...listRoot] });
    expect(cached.map((query) => query.queryKey[2])).toEqual([null]);
    expect(cached.every((query) => query.state.data === undefined)).toBe(true);
  });
});
