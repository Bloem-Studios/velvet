import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useHomepageFeed } from '../useHomepageFeed';
import { SessionAuthProvider } from '../../../../app/context/SessionAuthProvider';
import { SettingsProvider } from '../../../../app/context/SettingsProvider';

let librariesResponse: () => Response = () =>
  new Response(JSON.stringify({ items: [], nextCursor: null }));
let libraryRequests = 0;

describe('useHomepageFeed libraries state', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    libraryRequests = 0;
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: Request | string | URL) => {
        const path = new URL(
          input instanceof Request ? input.url : String(input),
          'http://localhost'
        ).pathname;
        if (path === '/api/v1/libraries') {
          libraryRequests += 1;
          return librariesResponse();
        }
        const value = path.endsWith('/entities')
          ? { items: [], nextCursor: null }
          : path.endsWith('/scenes')
            ? { items: [], nextCursor: null, total: 0 }
            : { authenticated: false };
        return new Response(JSON.stringify(value));
      })
    );
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  });

  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>
      <SessionAuthProvider>
        <SettingsProvider>{children}</SettingsProvider>
      </SessionAuthProvider>
    </QueryClientProvider>
  );

  const renderFeed = () =>
    renderHook(
      () =>
        useHomepageFeed({
          history: [],
          contentCategory: 'all',
          vrFilter: 'all',
          watchedSceneVisibility: 'show',
        }),
      { wrapper }
    );

  it('reports a libraries failure separately from zero libraries and retries only on request', async () => {
    librariesResponse = () =>
      new Response(JSON.stringify({ error: { message: 'internal detail' } }), { status: 503 });
    const { result } = renderFeed();

    await waitFor(() => expect(result.current.librariesError).toBe(true));
    expect(result.current.noLibraries).toBe(false);
    expect(result.current.isLoading).toBe(false);
    const requestsAfterFailure = libraryRequests;

    librariesResponse = () =>
      new Response(
        JSON.stringify({
          items: [{ id: 'library-1', name: 'Main' }],
          nextCursor: null,
        })
      );
    await act(async () => {
      await result.current.retryLibraries();
    });
    await waitFor(() => expect(result.current.librariesError).toBe(false));
    expect(result.current.libraryId).toBe('library-1');
    expect(libraryRequests).toBe(requestsAfterFailure + 1);
  });

  it('reports a server with no libraries yet without an error', async () => {
    librariesResponse = () => new Response(JSON.stringify({ items: [], nextCursor: null }));
    const { result } = renderFeed();

    await waitFor(() => expect(result.current.noLibraries).toBe(true));
    expect(result.current.librariesError).toBe(false);
    expect(result.current.isLoading).toBe(false);
  });
});
