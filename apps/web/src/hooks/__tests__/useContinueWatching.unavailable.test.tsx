import React from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { VelvetSdkError } from '../../platform/velvet/sdkTransport';

const listAccountContinue = vi.fn();
// Whether the browser holds a Velvet session; each test starts signed in.
const browserSession = vi.hoisted(() => ({ signedIn: true }));

vi.mock('../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ isAuthenticated: browserSession.signedIn }),
}));
vi.mock('../../platform/query/sessionAuthQueryOptions', () => ({
  isSessionAuthenticated: async () => browserSession.signedIn,
  getAuthenticatedSessionUser: async () => ({ id: 'viewer', sub: 'viewer' }),
}));
vi.mock('../../platform/velvet/accountStateSdk', () => ({
  listAccountContinue: (...args: unknown[]) => listAccountContinue(...args),
  putSceneResume: vi.fn(),
}));
vi.mock('../../modules/user-data/localPlaybackProgress', () => ({
  loadLocalPlaybackProgress: async () => [
    {
      sceneId: 'scene-1',
      positionSeconds: 45,
      durationSeconds: 100,
      completed: false,
      updatedAt: 1,
    },
  ],
}));

import { clearJellyfinSession, setJellyfinSession } from '../../modules/jellyfin/jellyfinSession';
import { useContinueWatching } from '../usePlaybackProgress';
import { usePlaybackProgressItems } from '../usePlaybackProgressItems';

const wrapper = ({ children }: { children: React.ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    {children}
  </QueryClientProvider>
);

describe('useContinueWatching user data availability', () => {
  beforeEach(() => {
    listAccountContinue.mockReset();
    browserSession.signedIn = true;
  });
  it.each([
    [403, 'command_forbidden'],
    [503, 'user_data_unavailable'],
  ] as const)('reports unavailable user data for %s %s', async (status, code) => {
    listAccountContinue.mockRejectedValueOnce(
      new VelvetSdkError('refused', code, { status, method: 'GET' })
    );

    const { result } = renderHook(() => useContinueWatching(), { wrapper });

    await waitFor(() => expect(result.current.userDataUnavailable).toBe(true));
    expect(result.current.scenes).toEqual([]);
  });

  it('does not report it for an empty rail', async () => {
    listAccountContinue.mockResolvedValueOnce({ items: [] });

    const { result } = renderHook(() => useContinueWatching(), { wrapper });

    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(result.current.userDataUnavailable).toBe(false);
  });
  it('shares Continue pages between Home and card progress', async () => {
    const item = (index: number) => ({
      scene: { id: `scene-${index}` },
      positionMs: 40500,
      durationMs: 100000,
      updatedAt: '2024-03-01T00:00:00Z',
    });
    listAccountContinue
      .mockResolvedValueOnce({
        items: Array.from({ length: 50 }, (_, index) => item(index)),
        nextCursor: 'second-page',
      })
      .mockResolvedValueOnce({ items: [], nextCursor: 'third-page' })
      .mockResolvedValueOnce({ items: [item(100)], nextCursor: 'fourth-page' })
      .mockResolvedValueOnce({ items: [item(150)], nextCursor: 'beyond-cap' });
    const { result } = renderHook(
      () => ({ rail: useContinueWatching(), cards: usePlaybackProgressItems(true) }),
      { wrapper }
    );

    await waitFor(() => expect(result.current.cards.items).toHaveLength(52));
    expect(result.current.rail.scenes).toEqual(result.current.cards.items);
    expect(result.current.cards.items[50]).toMatchObject({
      sceneId: 'scene-100',
      positionSeconds: 40.5,
    });
    expect(listAccountContinue.mock.calls.map(([, page]) => page)).toEqual([
      { limit: 50, cursor: undefined },
      { limit: 50, cursor: 'second-page' },
      { limit: 50, cursor: 'third-page' },
      { limit: 50, cursor: 'fourth-page' },
    ]);
  });

  // TV mode (the in-app Jellyfin sign-in) reads the same Core rail as any signed-in session.
  it('reads TV-mode Continue and card progress from Core, not the Jellyfin adapter', async () => {
    setJellyfinSession({ accessToken: 'viewer:abcd', userId: 'user-1' });
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    listAccountContinue.mockResolvedValue({
      items: [
        {
          scene: { id: 'scene-core' },
          positionMs: 30000,
          durationMs: 100000,
          updatedAt: '2024-03-01T00:00:00Z',
        },
      ],
      nextCursor: null,
    });
    try {
      const { result } = renderHook(
        () => ({ rail: useContinueWatching(), cards: usePlaybackProgressItems(true) }),
        { wrapper }
      );

      await waitFor(() => expect(result.current.rail.scenes).toHaveLength(1));
      expect(result.current.rail.scenes[0]).toMatchObject({
        sceneId: 'scene-core',
        positionSeconds: 30,
      });
      await waitFor(() => expect(result.current.cards.items).toEqual(result.current.rail.scenes));
      expect(fetchSpy.mock.calls.filter(([url]) => String(url).includes('/jellyfin/'))).toEqual([]);
    } finally {
      fetchSpy.mockRestore();
      clearJellyfinSession();
    }
  });

  // A device-code playback without a browser session keeps its progress in this browser; the
  // rail shows it, as card progress does.
  it('reads signed-out TV-mode Continue and card progress from this browser', async () => {
    browserSession.signedIn = false;
    setJellyfinSession({ accessToken: 'viewer:abcd', userId: 'user-1' });
    try {
      const { result } = renderHook(
        () => ({ rail: useContinueWatching(), cards: usePlaybackProgressItems(true) }),
        { wrapper }
      );

      await waitFor(() => expect(result.current.rail.scenes).toHaveLength(1));
      expect(result.current.rail.scenes[0]).toMatchObject({
        sceneId: 'scene-1',
        positionSeconds: 45,
      });
      expect(result.current.rail.userDataUnavailable).toBe(false);
      await waitFor(() => expect(result.current.cards.items).toEqual(result.current.rail.scenes));
      expect(listAccountContinue).not.toHaveBeenCalled();
    } finally {
      clearJellyfinSession();
    }
  });

  it('keeps the rail off for a signed-out browser outside TV mode', async () => {
    browserSession.signedIn = false;
    const { result } = renderHook(() => useContinueWatching(), { wrapper });

    expect(result.current.isLoading).toBe(false);
    expect(result.current.scenes).toEqual([]);
    expect(listAccountContinue).not.toHaveBeenCalled();
  });

  it('restores this account’s browser progress when signed-in rails are unavailable', async () => {
    listAccountContinue.mockRejectedValueOnce(
      new VelvetSdkError('Unavailable', 'user_data_unavailable', { status: 503, method: 'GET' })
    );
    const { result } = renderHook(() => usePlaybackProgressItems(true), { wrapper });
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(result.current.items).toMatchObject([{ sceneId: 'scene-1' }]);
  });
});
