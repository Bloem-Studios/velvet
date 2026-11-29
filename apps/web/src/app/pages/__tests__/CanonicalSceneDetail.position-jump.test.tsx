import React from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import CanonicalSceneDetail from '../CanonicalSceneDetail';
import { SurfaceProvider } from '../../context/SurfaceProvider';
import { SettingsProvider } from '../../context/SettingsProvider';
import { FavoritesProvider } from '../../context/FavoritesProvider';
import { queryClient as appQueryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { LIBRARY_ID, SCENE_ID, createFixtureNetwork } from '../../../perf/fixtureNetwork';

// Position chips jump to their section in the scene's player.

vi.mock('../../context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({
    user: { id: 'viewer', sub: 'viewer', roles: ['user'] },
    isLoading: false,
    isAuthenticated: true,
  }),
}));

interface PlayerProps {
  renditionId: string;
  chapters?: Array<{ title: string; startTime: number }>;
  onReady?: (video: HTMLVideoElement) => void;
  onCurrentTimeChange?: (position: number) => void;
}

const player = vi.hoisted(() => ({ renders: 0, latest: undefined as undefined | PlayerProps }));

vi.mock('../../../components/CanonicalPlaybackPlayer', () => ({
  default: (props: PlayerProps) => {
    player.renders += 1;
    player.latest = props;
    return <div data-testid="scene-player">{props.renditionId}</div>;
  },
}));

// The jump must go through playback trust's chosen-position entry point, so a resume point it is
// still waiting to apply does not undo it.
const chosen = vi.hoisted(() => ({ seeks: [] as number[] }));
vi.mock('../../../utils/playbackTrust', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../../utils/playbackTrust')>();
  return {
    ...actual,
    seekToChosenPosition: (media: HTMLMediaElement, seconds: number) => {
      chosen.seeks.push(seconds);
      actual.seekToChosenPosition(media, seconds);
    },
  };
});

class InertIntersectionObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}

const tag = (index: number, name: string) => ({
  id: `00000000-0000-4000-8000-00000000300${index}`,
  libraryId: LIBRARY_ID,
  kind: 'tag',
  name,
  description: '',
  sceneCount: 1,
  artworkState: 'missing',
  artworkUrl: '',
  parentId: null,
  createdAt: '2026-08-11T00:00:00Z',
  updatedAt: '2026-08-11T00:00:00Z',
});

const marker = (
  title: string,
  startMs: number,
  editionTimings: Array<{ editionId: string; startMs: number; endMs: number | null }> = []
) => ({
  id: `marker-${title}-${startMs}`,
  sceneId: SCENE_ID,
  title,
  startMs,
  endMs: null,
  tags: [],
  artwork: { id: '', status: 'missing', url: '' },
  editionTimings,
  createdAt: '2026-11-13T00:00:00Z',
  updatedAt: '2026-11-13T00:00:00Z',
});

// Reverse Cowgirl sits at 15:00 in the file but 6:40 in the selected edition (edition-1).
const POSITION_MARKERS = [
  marker('Cowgirl Costume', 50_000),
  marker('Cowgirl', 100_000),
  marker('Reverse Cowgirl', 900_000, [{ editionId: 'edition-1', startMs: 400_000, endMs: null }]),
];

const fakeVideo = () => {
  const video = {
    currentTime: 0,
    paused: true,
    // False once the player's retry has unmounted this element.
    isConnected: true,
    play: vi.fn(() => {
      video.paused = false;
      return Promise.resolve();
    }),
  };
  return video;
};

describe('CanonicalSceneDetail position chips', () => {
  let markers: unknown[];
  let client: QueryClient;

  const renderDetail = () => {
    client = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    return render(
      <QueryClientProvider client={client}>
        <SettingsProvider>
          <SurfaceProvider>
            <FavoritesProvider>
              <TanStackRouterTestProvider initialEntries={[`/scene/${SCENE_ID}`]}>
                <CanonicalSceneDetail requestedSceneId={SCENE_ID} />
              </TanStackRouterTestProvider>
            </FavoritesProvider>
          </SurfaceProvider>
        </SettingsProvider>
      </QueryClientProvider>
    );
  };

  // The chip is the list item when it is a badge and the button inside it when it jumps.
  const featureChip = (group: string) =>
    screen
      .queryByRole('list', { name: 'Features' })
      ?.querySelector(`[data-position-chip="${group}"]`);

  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    player.latest = undefined;
    chosen.seeks = [];
    markers = POSITION_MARKERS;
    vi.stubGlobal('IntersectionObserver', InertIntersectionObserver);
    appQueryClient.clear();
    appQueryClient.setQueryData(queryKeys.session(), null);
    const network = createFixtureNetwork();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === `/api/v1/scenes/${SCENE_ID}/relationships/tag`) {
        return Response.json({ items: [tag(1, 'Cowgirl'), tag(2, 'Missionary')] });
      }
      if (url.pathname === `/api/v1/scenes/${SCENE_ID}/markers`) {
        return Response.json({
          items: markers,
          targets: [],
          total: markers.length,
          nextCursor: null,
        });
      }
      return network.fetch(input, init);
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('seeks the player to the next matching section in edition time, wrapping, and plays', async () => {
    renderDetail();
    const chip = await screen.findByRole('button', { name: 'Cowgirl, jump to 1:40' });
    // Missionary has no section, so it stays a plain badge.
    expect(screen.queryByRole('button', { name: /^Missionary/ })).toBeNull();
    expect(featureChip('lying')?.tagName).toBe('LI');

    const video = fakeVideo();
    await waitFor(() => expect(player.latest).toBeDefined());
    act(() => player.latest!.onReady?.(video as unknown as HTMLVideoElement));

    fireEvent.click(chip);
    expect(video.currentTime).toBe(100);
    expect(video.play).toHaveBeenCalledTimes(1);

    const playTo = (seconds: number) =>
      act(() => {
        video.currentTime = seconds;
        player.latest!.onCurrentTimeChange?.(seconds);
      });
    playTo(100.2);
    // Within a section, time updates do not re-render the page.
    const renders = player.renders;
    playTo(150);
    playTo(250.5);
    expect(player.renders).toBe(renders);
    fireEvent.click(await screen.findByRole('button', { name: 'Cowgirl, jump to 6:40' }));
    expect(video.currentTime).toBe(400);
    // Already playing: the jump only seeks.
    expect(video.play).toHaveBeenCalledTimes(1);

    playTo(450);
    fireEvent.click(await screen.findByRole('button', { name: 'Cowgirl, jump to 1:40' }));
    expect(video.currentTime).toBe(100);
    expect(chosen.seeks).toEqual([100, 400, 100]);
  });

  it('jumps once the player is ready when a chip is chosen before it is', async () => {
    renderDetail();
    fireEvent.click(await screen.findByRole('button', { name: 'Cowgirl, jump to 1:40' }));

    const video = fakeVideo();
    await waitFor(() => expect(player.latest).toBeDefined());
    act(() => player.latest!.onReady?.(video as unknown as HTMLVideoElement));
    expect(video.currentTime).toBe(100);
    expect(video.play).toHaveBeenCalledTimes(1);
    // Applied in onReady, still as a chosen position.
    expect(chosen.seeks).toEqual([100]);
  });

  it('seeks the new player when a chip is chosen while playback reloads', async () => {
    renderDetail();
    const chip = await screen.findByRole('button', { name: 'Cowgirl, jump to 1:40' });
    await waitFor(() => expect(player.latest).toBeDefined());
    const before = fakeVideo();
    act(() => player.latest!.onReady?.(before as unknown as HTMLVideoElement));

    // Try again clears the playback plan, which unmounts the video until the stream is prepared.
    before.isConnected = false;
    fireEvent.click(chip);
    expect(before.currentTime).toBe(0);
    expect(before.play).not.toHaveBeenCalled();

    const after = fakeVideo();
    act(() => player.latest!.onReady?.(after as unknown as HTMLVideoElement));
    expect(after.currentTime).toBe(100);
    expect(after.play).toHaveBeenCalledTimes(1);
  });

  it('names where the chip goes when sections arrive after the playhead moved', async () => {
    markers = [];
    renderDetail();
    await waitFor(() => expect(player.latest).toBeDefined());
    const video = fakeVideo();
    act(() => player.latest!.onReady?.(video as unknown as HTMLVideoElement));
    // Scrubbed to 4:10 and paused; no sections yet, so nothing re-rendered.
    act(() => {
      video.currentTime = 250;
      player.latest!.onCurrentTimeChange?.(250);
    });

    markers = POSITION_MARKERS;
    await act(() => client.invalidateQueries({ queryKey: queryKeys.sceneMarkers(SCENE_ID) }));

    const chip = await screen.findByRole('button', { name: 'Cowgirl, jump to 6:40' });
    fireEvent.click(chip);
    expect(video.currentTime).toBe(400);
  });

  it('turns a chip into a button when its sections arrive after the first render', async () => {
    markers = [];
    renderDetail();
    await waitFor(() => expect(featureChip('riding')).not.toBeNull());
    await waitFor(() => expect(player.latest).toBeDefined());
    expect(featureChip('riding')?.tagName).toBe('LI');
    expect(screen.queryByRole('button', { name: /^Cowgirl/ })).toBeNull();

    // An on-open lookup fills the markers; the player's markers query reads them again.
    markers = POSITION_MARKERS;
    await act(() => client.invalidateQueries({ queryKey: queryKeys.sceneMarkers(SCENE_ID) }));

    expect(await screen.findByRole('button', { name: 'Cowgirl, jump to 1:40' })).toBeVisible();
    // The chips read the same chapters the player was given.
    expect(player.latest!.chapters?.map((chapter) => chapter.startTime)).toEqual([50, 100, 400]);
  });
});
