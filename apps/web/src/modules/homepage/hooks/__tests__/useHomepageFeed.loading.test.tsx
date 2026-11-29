import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useHomepageFeed } from '../useHomepageFeed';
import { SessionAuthProvider } from '../../../../app/context/SessionAuthProvider';
import { SettingsProvider } from '../../../../app/context/SettingsProvider';
import type { ContinueWatchingProgress } from '../../../../platform/query/continueWatchingQueryOptions';

let continueProgress: ContinueWatchingProgress[] = [];
let summaryRequests: string[] = [];

vi.mock('../../../../hooks/usePlaybackProgress', () => ({
  useContinueWatching: () => ({ scenes: continueProgress, isLoading: false }),
}));

const scene = {
  id: 'scene-1',
  libraryId: 'library-1',
  title: 'Scene',
  description: '',
  performers: [],
  studios: [],
  tags: [],
  durationMs: 60000,
  width: 1920,
  height: 1080,
  isVr: false,
  interactive: false,
  organized: false,
  createdAt: '2026-09-08T00:00:00Z',
  updatedAt: '2026-09-08T00:00:00Z',
  artworkState: 'missing',
  artworkUrl: '',
  previewState: 'missing',
  previewUrl: '',
} satisfies NonNullable<ContinueWatchingProgress['scene']>;

let releaseScenes: (() => void) | null = null;
let holdScenes = false;

describe('useHomepageFeed loading state', () => {
  let client: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    holdScenes = false;
    releaseScenes = null;
    continueProgress = [];
    summaryRequests = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: Request | string | URL) => {
        const url = new URL(
          input instanceof Request ? input.url : String(input),
          'http://localhost'
        );
        const path = url.pathname;
        if (path === '/api/v1/scenes/summaries') {
          summaryRequests.push(url.searchParams.get('ids') ?? '');
          return Response.json({
            items: [
              {
                requestedId: 'browser-old',
                scene: { ...scene, id: 'survivor', title: 'Current browser scene' },
              },
            ],
          });
        }
        if (path === '/api/v1/libraries/library-1/scenes' && holdScenes) {
          await new Promise<void>((resolve) => {
            releaseScenes = resolve;
          });
        }
        const value =
          path === '/api/v1/libraries'
            ? { items: [{ id: 'library-1', name: 'Main' }], nextCursor: null }
            : path === '/api/v1/libraries/library-1/scenes'
              ? { items: [scene], nextCursor: null, total: 1 }
              : path.endsWith('/entities')
                ? { items: [], nextCursor: null }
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

  it('reports loading until the first scenes arrive, but not during a background refetch', async () => {
    const { result } = renderHook(
      () =>
        useHomepageFeed({
          history: [],
          contentCategory: 'all',
          vrFilter: 'all',
          watchedSceneVisibility: 'show',
        }),
      { wrapper }
    );

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.newContentPool).toHaveLength(1));
    expect(result.current.isLoading).toBe(false);

    holdScenes = true;
    act(() => {
      void client.refetchQueries({ queryKey: ['velvet', 'homepage-scenes'] });
    });
    await waitFor(() => expect(releaseScenes).not.toBeNull());
    expect(result.current.isLoading).toBe(false);
    expect(result.current.newContentPool).toHaveLength(1);

    await act(async () => {
      releaseScenes?.();
    });
  });

  it('keeps current Continue metadata and batches only the entries that would use saved history', async () => {
    const progress = (sceneId: string): ContinueWatchingProgress => ({
      sceneId,
      positionSeconds: 30,
      durationSeconds: 60,
      updatedAt: 10,
      completed: false,
    });
    continueProgress = [
      {
        ...progress('from-core'),
        scene: { ...scene, id: 'from-core', title: 'Current synced scene' },
      },
      progress('browser-old'),
      progress('deleted'),
    ];
    const history = continueProgress.map(({ sceneId }) => ({
      id: sceneId,
      title: `Saved ${sceneId}`,
      viewedAt: 5,
    }));
    const { result } = renderHook(
      () =>
        useHomepageFeed({
          recommendationMode: 'local',
          history,
          contentCategory: 'all',
          vrFilter: 'all',
          watchedSceneVisibility: 'show',
        }),
      { wrapper }
    );

    await waitFor(() =>
      expect(result.current.continueWatchingScenes.map(({ id, title }) => [id, title])).toEqual([
        ['from-core', 'Current synced scene'],
        ['survivor', 'Current browser scene'],
      ])
    );
    expect(summaryRequests).toEqual(['browser-old,deleted']);
    expect(result.current.continueWatchingScenes[1]._playbackProgress.positionSeconds).toBe(30);
  });
});
