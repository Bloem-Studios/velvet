import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// The legacy Stash preloader read through `/api/graphql`. It is gone; these tests keep route
// preloading from growing a new client GraphQL read.
const requestedPaths = () =>
  vi
    .mocked(fetch)
    .mock.calls.map(
      ([input]) =>
        new URL(input instanceof Request ? input.url : String(input), 'http://localhost').pathname
    );

const graphqlRequests = () => requestedPaths().filter((path) => path.startsWith('/api/graphql'));

describe('appRouter route preloading', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );
  });

  afterEach(async () => {
    vi.unstubAllGlobals();
    const { queryClient } = await import('../../query/client');
    queryClient.clear();
  });

  it('does not read Stash GraphQL when preloading canonical scene browse', async () => {
    const { appRouter } = await import('../appRouter');

    await appRouter.preloadRoute({ to: '/scenes' });
    await appRouter.preloadRoute({
      to: '/scenes',
      search: { q: 'room', dir: 'ASC', interactive: 'true' },
    });

    expect(graphqlRequests()).toEqual([]);
  });

  it('does not read Stash GraphQL when preloading entity, search or image routes', async () => {
    const { appRouter } = await import('../appRouter');

    await appRouter.preloadRoute({ to: '/performers' });
    await appRouter.preloadRoute({ to: '/search', search: { q: 'room', tab: 'studios' } });
    await appRouter.preloadRoute({ to: '/images' });

    expect(graphqlRequests()).toEqual([]);
  });

  it('preloads scene browse and a scene through the Velvet SDK, never Stash GraphQL, when signed in', async () => {
    const { appRouter } = await import('../appRouter');
    const { queryClient } = await import('../../query/client');
    const { queryKeys } = await import('../../query/keys');
    vi.mocked(fetch).mockImplementation(async (input) => {
      const path = new URL(input instanceof Request ? input.url : String(input), 'http://localhost')
        .pathname;
      if (path === '/api/v1/libraries') {
        return Response.json({ items: [{ id: 'library-1', name: 'Main' }], nextCursor: null });
      }
      return Response.json({ items: [], nextCursor: null });
    });
    queryClient.setQueryData(queryKeys.session(), { id: 'viewer', name: 'Viewer', email: '' });
    const sceneId = '00000000-0000-4000-8000-000000000002';

    await appRouter.preloadRoute({ to: '/scenes', search: { q: 'room' } });
    await appRouter.preloadRoute({ to: '/scene/$id', params: { id: sceneId } });

    await vi.waitFor(() =>
      expect(requestedPaths()).toEqual(
        expect.arrayContaining([
          '/api/v1/libraries/library-1/scenes',
          `/api/v1/scenes/${sceneId}`,
          `/api/v1/scenes/${sceneId}/relationships/performer`,
        ])
      )
    );
    expect(graphqlRequests()).toEqual([]);
  });
});
