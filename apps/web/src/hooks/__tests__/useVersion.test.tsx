import type { PropsWithChildren } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { queryKeys } from '../../platform/query/keys';

const VERSION_INFO = {
  version: '1.2.3',
  name: 'Velvet',
  buildTime: '2026-07-13T12:00:00.000Z',
};

const createQueryClient = () => new QueryClient();

const createWrapper = (queryClient: QueryClient) =>
  function QueryWrapper({ children }: PropsWithChildren) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
  };

const successfulVersionResponse = () =>
  Promise.resolve({
    ok: true,
    status: 200,
    statusText: 'OK',
    json: async () => VERSION_INFO,
  } as Response);

describe('useVersion', () => {
  let useVersion: typeof import('../useVersion').useVersion;

  beforeEach(async () => {
    vi.resetModules();
    ({ useVersion } = await import('../useVersion'));
    vi.stubGlobal('fetch', vi.fn(successfulVersionResponse));
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('uses the shared Query cache before requesting the version endpoint', () => {
    const queryClient = createQueryClient();
    queryClient.setQueryData(queryKeys.version(), VERSION_INFO);

    const { result } = renderHook(() => useVersion(), {
      wrapper: createWrapper(queryClient),
    });

    expect(result.current).toEqual({
      versionInfo: VERSION_INFO,
      loading: false,
      error: null,
    });
    expect(fetch).not.toHaveBeenCalled();
  });

  it('deduplicates concurrent version consumers', async () => {
    const queryClient = createQueryClient();
    const wrapper = createWrapper(queryClient);

    const first = renderHook(() => useVersion(), { wrapper });
    const second = renderHook(() => useVersion(), { wrapper });

    await waitFor(() => {
      expect(first.result.current.versionInfo).toEqual(VERSION_INFO);
      expect(second.result.current.versionInfo).toEqual(VERSION_INFO);
    });

    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it('returns the current failure fallback when version loading fails', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(() =>
        Promise.resolve({
          ok: false,
          status: 503,
          statusText: 'Service Unavailable',
        } as Response)
      )
    );
    const queryClient = createQueryClient();

    const { result } = renderHook(() => useVersion(), {
      wrapper: createWrapper(queryClient),
    });

    await waitFor(() => {
      expect(result.current).toEqual({
        versionInfo: null,
        loading: false,
        error: 'HTTP 503: Service Unavailable',
      });
    });
  });
});
