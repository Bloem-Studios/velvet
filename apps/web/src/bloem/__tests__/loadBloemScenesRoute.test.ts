import { QueryClient } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { queryKeys } from '../../platform/query/keys';
import { reloadCurrentLibraryFromStorage } from '../currentLibrary';
import { loadBloemScenesRoute } from '../loadBloemScenesRoute';

const upstream = vi.hoisted(() => ({ loadScenesRoute: vi.fn(async () => undefined) }));

vi.mock('../../platform/router/routeLoaders', () => ({
  loadScenesRoute: upstream.loadScenesRoute,
}));

const movieLibraryId = '00000000-0000-4000-8000-000000000001';
const otherLibraryId = '00000000-0000-4000-8000-000000000002';

const mockFetch = (config: Response | (() => Response)) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(
      input instanceof Request ? input.url : String(input),
      window.location.origin
    );
    if (url.pathname === '/api/bloem/config') {
      return typeof config === 'function' ? config() : config.clone();
    }
    if (url.pathname === '/api/v1/libraries') {
      return Response.json({
        items: [
          { id: otherLibraryId, name: 'Clips' },
          { id: movieLibraryId, name: 'Movies' },
        ],
        nextCursor: null,
      });
    }
    return new Response(null, { status: 404 });
  });

const signedInClient = () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(queryKeys.session(), { id: 'viewer', sub: 'viewer' });
  return client;
};

describe('loadBloemScenesRoute', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    reloadCurrentLibraryFromStorage();
    upstream.loadScenesRoute.mockClear();
    client = signedInClient();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('skips upstream’s Scenes read in a movie library', async () => {
    mockFetch(Response.json({ movieLibraryIds: [movieLibraryId] }));
    await loadBloemScenesRoute(client, { library: movieLibraryId });
    expect(upstream.loadScenesRoute).not.toHaveBeenCalled();
  });

  it('skips it for the current library when the address names none', async () => {
    mockFetch(Response.json({ movieLibraryIds: [movieLibraryId] }));
    localStorage.setItem('bloem.currentLibraryId', movieLibraryId);
    reloadCurrentLibraryFromStorage();
    await loadBloemScenesRoute(client, {});
    expect(upstream.loadScenesRoute).not.toHaveBeenCalled();
  });

  it('runs upstream’s loader in any other library', async () => {
    mockFetch(Response.json({ movieLibraryIds: [movieLibraryId] }));
    const search = { library: otherLibraryId };
    await loadBloemScenesRoute(client, search);
    expect(upstream.loadScenesRoute).toHaveBeenCalledWith(client, search);
  });

  it('reads nothing for a signed-out visitor', async () => {
    const fetchMock = mockFetch(Response.json({ movieLibraryIds: [movieLibraryId] }));
    client.setQueryData(queryKeys.session(), null);
    await loadBloemScenesRoute(client, { library: movieLibraryId });
    expect(fetchMock).not.toHaveBeenCalled();
    expect(upstream.loadScenesRoute).toHaveBeenCalledTimes(1);
  });

  it('runs upstream’s loader when the config fails or names no movie library', async () => {
    mockFetch(() => new Response(null, { status: 401 }));
    await loadBloemScenesRoute(client, { library: movieLibraryId });
    expect(upstream.loadScenesRoute).toHaveBeenCalledTimes(1);

    vi.restoreAllMocks();
    client = signedInClient();
    mockFetch(Response.json({ movieLibraryIds: [] }));
    await loadBloemScenesRoute(client, { library: movieLibraryId });
    expect(upstream.loadScenesRoute).toHaveBeenCalledTimes(2);
  });
});
