import React, { useCallback } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import {
  QueryClient,
  QueryClientProvider,
  useInfiniteQuery,
  useQuery,
} from '@tanstack/react-query';
import { describe, expect, it } from 'vitest';

import {
  DIRECTORY_RESTART_LIMIT,
  restartDirectoryWalk,
  useDirectoryCursorRestart,
} from '../directoryCursor';
import { VelvetSdkError } from '../sdkTransport';

interface Page {
  items: string[];
  nextCursor: string | null;
}

/**
 * A directory server: cursors belong to one snapshot generation, and expire() drops the
 * snapshot, as eviction or a restart does. The letter index rebuilds it, as Core's does.
 */
const directoryServer = () => {
  const server = {
    generation: 0,
    letterCalls: 0,
    pageCalls: [] as string[],
    expireOnEveryPage: false,
    expireBeforeFirstPage: false,
    expire() {
      server.generation += 1;
    },
    async letters() {
      server.letterCalls += 1;
      return { A: `g${server.generation}:A` };
    },
    async page(cursor: string): Promise<Page> {
      server.pageCalls.push(cursor);
      if (server.expireBeforeFirstPage) {
        server.expireBeforeFirstPage = false;
        server.expire();
      }
      const [generation, position] = cursor.split(':');
      if (server.expireOnEveryPage || generation !== `g${server.generation}`) {
        if (server.expireOnEveryPage) server.expire();
        throw new VelvetSdkError('The directory changed', 'directory_cursor_expired', {
          status: 409,
          method: 'GET',
        });
      }
      const index = position === 'A' ? 0 : Number(position);
      return {
        items: [`item-${index}`],
        nextCursor: index < 3 ? `g${server.generation}:${index + 1}` : null,
      };
    },
  };
  return server;
};

// An A-Z walk as the directory page runs it: the letter index gives the start cursor, the
// infinite query pages from it, and a restart refetches the index and resets the walk.
const renderWalk = (server: ReturnType<typeof directoryServer>) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  const wrapper = ({ children }: React.PropsWithChildren) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(
    () => {
      const letters = useQuery({ queryKey: ['letters'], queryFn: () => server.letters() });
      const start = letters.data?.A ?? '';
      const pages = useInfiniteQuery({
        queryKey: ['pages', start],
        queryFn: ({ pageParam }) => server.page(pageParam),
        initialPageParam: start,
        getNextPageParam: (last: Page) => last.nextCursor,
        enabled: letters.isSuccess,
      });
      const { refetch } = letters;
      const restart = useCallback(
        () =>
          restartDirectoryWalk(
            async () => (await refetch()).data?.A ?? '',
            start,
            () => client.resetQueries({ queryKey: ['pages', start], exact: true })
          ),
        [refetch, start]
      );
      const state = useDirectoryCursorRestart(pages, restart, 'performers:A');
      return { pages, state };
    },
    { wrapper }
  );
};

const settled = async (view: ReturnType<typeof renderWalk>) => {
  await waitFor(() => {
    expect(view.result.current.pages.isFetching).toBe(false);
    expect(view.result.current.state.restarting).toBe(false);
  });
};

// A walk whose cursor expires restarts from a rebuilt start instead of resending the dead
// cursor, whether the first page, a later page or a refetch hit the expiry (the
// restart resent the expired letter cursor and the list stalled with no error).
describe('directory walk restart', () => {
  it('restarts a first page whose letter cursor expired', async () => {
    const server = directoryServer();
    server.expireBeforeFirstPage = true;
    const view = renderWalk(server);
    await waitFor(() => expect(view.result.current.pages.isSuccess).toBe(true));
    await settled(view);
    expect(view.result.current.pages.data?.pages[0]?.items).toEqual(['item-0']);
    expect(server.letterCalls).toBe(2);
    expect(server.pageCalls).toEqual(['g0:A', 'g1:A']);
  });

  it('restarts a walk whose next page expired, from the new start', async () => {
    const server = directoryServer();
    const view = renderWalk(server);
    await waitFor(() => expect(view.result.current.pages.isSuccess).toBe(true));
    server.expire();
    await act(async () => {
      await view.result.current.pages.fetchNextPage();
    });
    await waitFor(() => expect(server.pageCalls).toContain('g1:A'));
    await settled(view);
    expect(view.result.current.pages.isError).toBe(false);
    expect(view.result.current.pages.data?.pages.map((page) => page.items[0])).toEqual(['item-0']);
    expect(server.pageCalls).toEqual(['g0:A', 'g0:1', 'g1:A']);
  });

  it('restarts a refetch that met an expired cursor', async () => {
    const server = directoryServer();
    const view = renderWalk(server);
    await waitFor(() => expect(view.result.current.pages.isSuccess).toBe(true));
    await act(async () => {
      await view.result.current.pages.fetchNextPage();
    });
    server.expire();
    await act(async () => {
      await view.result.current.pages.refetch();
    });
    await waitFor(() => expect(server.pageCalls).toContain('g1:A'));
    await settled(view);
    expect(view.result.current.pages.isError).toBe(false);
    expect(view.result.current.pages.data?.pages[0]?.items).toEqual(['item-0']);
  });

  it('stops after its restarts and reports the expiry', async () => {
    const server = directoryServer();
    server.expireOnEveryPage = true;
    const view = renderWalk(server);
    await waitFor(() => expect(view.result.current.state.exhausted).toBe(true));
    await settled(view);
    const calls = server.pageCalls.length;
    expect(calls).toBe(DIRECTORY_RESTART_LIMIT + 1);
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(server.pageCalls.length).toBe(calls);
  });
});
