import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  CURRENT_LIBRARY_STORAGE_KEY,
  getCurrentLibraryId,
  reloadCurrentLibraryFromStorage,
  setCurrentLibraryId,
  subscribeCurrentLibrary,
} from '../currentLibrary';
import { queryClient } from '../../platform/query/client';
import { queryKeys } from '../../platform/query/keys';
import {
  getDefaultLibraryId,
  resolveLibraryId,
  useLibrarySelection,
} from '../../platform/velvet/librarySelection';
import { fetchSearchSuggestions } from '../../modules/search/searchClient';
import { useHomepageFeed } from '../../modules/homepage/hooks/useHomepageFeed';
import { SessionAuthProvider } from '../../app/context/SessionAuthProvider';
import { SettingsProvider } from '../../app/context/SettingsProvider';
import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import { LibraryUrlSync } from '../LibrarySwitcher';

const libraries = [
  { id: 'main', name: 'Main', createdAt: '', updatedAt: '' },
  { id: 'vr', name: 'VR', createdAt: '', updatedAt: '' },
];

let requests: URL[] = [];
const libraryPathsFor = (libraryId: string) =>
  requests
    .map((url) => url.pathname)
    .filter((path) => path.startsWith(`/api/v1/libraries/${libraryId}/`));

const stubCore = () =>
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: Request | string | URL) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      requests.push(url);
      const path = url.pathname;
      if (path === '/api/v1/system/info')
        return Response.json({ userData: { available: false, enabled: true } });
      if (path === '/api/v1/libraries')
        return Response.json({ items: libraries, nextCursor: null });
      if (/^\/api\/v1\/libraries\/[^/]+\/scenes$/.test(path))
        return Response.json({ items: [], nextCursor: null, total: 0 });
      if (/^\/api\/v1\/libraries\/[^/]+\/recommendations$/.test(path))
        return Response.json({
          items: [],
          nextCursor: null,
          revision: 'catalog',
          algorithmVersion: 'catalog-v1',
          diagnostics: {},
        });
      if (/^\/api\/v1\/libraries\/[^/]+\/entity-directory\/summary$/.test(path))
        return Response.json({ items: [], nextCursor: null, total: 0 });
      if (/^\/api\/v1\/libraries\/[^/]+\/search$/.test(path))
        return Response.json({ items: [], nextCursor: null, counts: {} });
      return Response.json({ authenticated: false });
    })
  );

describe('current library', () => {
  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    requests = [];
    stubCore();
  });

  afterEach(() => {
    cleanup();
    queryClient.clear();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('test_set_persists_and_notifies', () => {
    expect(getCurrentLibraryId()).toBeNull();
    const listener = vi.fn();
    const unsubscribe = subscribeCurrentLibrary(listener);

    setCurrentLibraryId('vr');
    expect(getCurrentLibraryId()).toBe('vr');
    expect(localStorage.getItem(CURRENT_LIBRARY_STORAGE_KEY)).toBe('vr');
    expect(listener).toHaveBeenCalledTimes(1);

    // The same library again changes nothing.
    setCurrentLibraryId('vr');
    expect(listener).toHaveBeenCalledTimes(1);

    // A fresh load reads the saved choice.
    reloadCurrentLibraryFromStorage();
    expect(getCurrentLibraryId()).toBe('vr');

    unsubscribe();
    setCurrentLibraryId('main');
    expect(listener).toHaveBeenCalledTimes(1);
    expect(getCurrentLibraryId()).toBe('main');

    // Private mode: storage throws, the switch still holds for this page.
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('quota', 'QuotaExceededError');
    });
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });
    expect(() => setCurrentLibraryId('vr')).not.toThrow();
    expect(getCurrentLibraryId()).toBe('vr');
    expect(() => reloadCurrentLibraryFromStorage()).not.toThrow();
    expect(getCurrentLibraryId()).toBeNull();
  });

  it('test_unknown_saved_library_falls_back_to_first', async () => {
    // An admin deleted the library this browser last used.
    localStorage.setItem(CURRENT_LIBRARY_STORAGE_KEY, 'deleted');
    reloadCurrentLibraryFromStorage();

    expect(resolveLibraryId(libraries)).toBe('main');
    await expect(getDefaultLibraryId()).resolves.toBe('main');

    const wrapper = ({ children }: { children: React.ReactNode }) =>
      React.createElement(QueryClientProvider, { client: queryClient }, children);
    const { result } = renderHook(() => useLibrarySelection(), { wrapper });
    await waitFor(() => expect(result.current.libraryId).toBe('main'));
    expect(result.current.isError).toBe(false);

    // An explicit choice (picker or URL) still wins over the saved one.
    expect(resolveLibraryId(libraries, '', 'vr')).toBe('vr');
    // A saved library that does exist is the default.
    setCurrentLibraryId('vr');
    expect(resolveLibraryId(libraries)).toBe('vr');
    expect(resolveLibraryId(undefined)).toBe('');
  });

  it('test_url_library_param_sets_current', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const renderAt = (entry: string) =>
      render(
        React.createElement(
          QueryClientProvider,
          { client },
          React.createElement(
            TanStackRouterTestProvider,
            { initialEntries: [entry] },
            React.createElement(LibraryUrlSync)
          )
        )
      );

    setCurrentLibraryId('main');
    const first = renderAt('/scenes?library=vr');
    await waitFor(() => expect(getCurrentLibraryId()).toBe('vr'));
    expect(localStorage.getItem(CURRENT_LIBRARY_STORAGE_KEY)).toBe('vr');
    first.unmount();

    // A link to a library that no longer exists keeps the saved choice.
    renderAt('/scenes?library=deleted');
    await waitFor(() =>
      expect(requests.some((url) => url.pathname === '/api/v1/libraries')).toBe(true)
    );
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(getCurrentLibraryId()).toBe('vr');
    client.clear();
  });

  it('test_admin_library_param_does_not_change_current_library', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const renderAt = (entry: string) =>
      render(
        React.createElement(
          QueryClientProvider,
          { client },
          React.createElement(
            TanStackRouterTestProvider,
            { initialEntries: [entry] },
            React.createElement(LibraryUrlSync)
          )
        )
      );

    // Admin's `library` is the library being administered, not the one being browsed.
    setCurrentLibraryId('main');
    for (const entry of ['/admin?library=vr', '/admin/performers/review?library=vr']) {
      const view = renderAt(entry);
      await waitFor(() => expect(client.getQueryData(queryKeys.libraries())).toBeTruthy());
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(getCurrentLibraryId(), entry).toBe('main');
      expect(localStorage.getItem(CURRENT_LIBRARY_STORAGE_KEY), entry).toBe('main');
      view.unmount();
    }

    // A browse route still carries its library over.
    renderAt('/scenes?library=vr');
    await waitFor(() => expect(getCurrentLibraryId()).toBe('vr'));
    client.clear();
  });

  it('test_every_default_follows_current_library', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: React.ReactNode }) =>
      React.createElement(
        QueryClientProvider,
        { client },
        React.createElement(
          SessionAuthProvider,
          null,
          React.createElement(SettingsProvider, null, children)
        )
      );
    // Separate roots, so Home re-renders on a switch by itself and not through the selection.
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
    const selection = renderHook(() => useLibrarySelection(), { wrapper });

    // Before a switch: the first library.
    await waitFor(() => expect(libraryPathsFor('main')).toContain('/api/v1/libraries/main/scenes'));
    await waitFor(() =>
      expect(libraryPathsFor('main')).toContain('/api/v1/libraries/main/entity-directory/summary')
    );
    expect(selection.result.current.libraryId).toBe('main');
    expect(libraryPathsFor('vr')).toEqual([]);

    act(() => setCurrentLibraryId('vr'));

    // Home: scene rails and the performer row read the new library.
    await waitFor(() => expect(libraryPathsFor('vr')).toContain('/api/v1/libraries/vr/scenes'));
    await waitFor(() =>
      expect(libraryPathsFor('vr')).toContain('/api/v1/libraries/vr/entity-directory/summary')
    );
    expect(selection.result.current.libraryId).toBe('vr');

    // Callers outside React (catalog reads, settings).
    await expect(getDefaultLibraryId()).resolves.toBe('vr');

    // Header search.
    requests = [];
    await fetchSearchSuggestions('room');
    expect(libraryPathsFor('vr')).toEqual(['/api/v1/libraries/vr/search']);
    expect(libraryPathsFor('main')).toEqual([]);
    client.clear();
  });
});
