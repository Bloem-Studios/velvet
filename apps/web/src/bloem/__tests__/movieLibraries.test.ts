import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { isVrLibrary, useMovieLibraryIds, useVrLibraryIds } from '../movieLibraries';

const MOVIES = '00000000-0000-4000-8000-000000000001';
const VR = '00000000-0000-4000-8000-000000000002';

describe('movieLibraries', () => {
  let client: QueryClient;
  const wrapper = ({ children }: { children: React.ReactNode }) =>
    React.createElement(QueryClientProvider, { client }, children);

  beforeEach(() => {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  });

  it('reads the movie library ids from the gateway config', async () => {
    const fetchMock = vi.fn(async () => Response.json({ movieLibraryIds: [MOVIES] }));
    vi.stubGlobal('fetch', fetchMock);
    const { result } = renderHook(() => useMovieLibraryIds(), { wrapper });
    expect(result.current.size).toBe(0);
    await waitFor(() => expect(result.current.has(MOVIES)).toBe(true));
    expect(fetchMock).toHaveBeenCalledWith('/api/bloem/config', expect.anything());
    expect(client.getQueryData(['bloem', 'config'])).toEqual({
      movieLibraryIds: [MOVIES],
      vrLibraryIds: [],
    });
  });

  it('reads the VR library ids from the same config', async () => {
    const fetchMock = vi.fn(async () =>
      Response.json({ movieLibraryIds: [MOVIES], vrLibraryIds: [VR, 42] })
    );
    vi.stubGlobal('fetch', fetchMock);
    const { result } = renderHook(() => ({ vr: useVrLibraryIds(), movies: useMovieLibraryIds() }), {
      wrapper,
    });
    await waitFor(() => expect(result.current.vr.has(VR)).toBe(true));
    expect(result.current.vr.size).toBe(1);
    expect(result.current.movies.has(MOVIES)).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(isVrLibrary(result.current.vr, VR.toUpperCase())).toBe(true);
    expect(isVrLibrary(result.current.vr, MOVIES)).toBe(false);
    expect(isVrLibrary(result.current.vr, undefined)).toBe(false);
  });

  it('test_old_gateway_without_vr_ids_is_fine', async () => {
    // A gateway from before the VR setting answers with movie ids only.
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => Response.json({ movieLibraryIds: [MOVIES] }))
    );
    const { result } = renderHook(() => ({ vr: useVrLibraryIds(), movies: useMovieLibraryIds() }), {
      wrapper,
    });
    await waitFor(() => expect(result.current.movies.has(MOVIES)).toBe(true));
    expect(result.current.vr.size).toBe(0);
    expect(client.getQueryData(['bloem', 'config'])).toEqual({
      movieLibraryIds: [MOVIES],
      vrLibraryIds: [],
    });
  });

  it('test_config_failure_means_no_movie_libraries', async () => {
    for (const failing of [
      vi.fn(async () => new Response('', { status: 401 })),
      vi.fn(async () => new Response('', { status: 500 })),
      vi.fn(async () => {
        throw new TypeError('network down');
      }),
      vi.fn(async () => Response.json({ movieLibraryIds: 'nope' })),
    ]) {
      client.clear();
      vi.stubGlobal('fetch', failing);
      const { result, unmount } = renderHook(() => useMovieLibraryIds(), { wrapper });
      await waitFor(() => expect(failing).toHaveBeenCalled());
      await new Promise((resolve) => setTimeout(resolve, 10));
      expect(result.current.size).toBe(0);
      expect(result.current.has(MOVIES)).toBe(false);
      unmount();
    }
  });
});
