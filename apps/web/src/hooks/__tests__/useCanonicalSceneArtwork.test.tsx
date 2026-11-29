import React from 'react';
import { act, renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import {
  CANONICAL_ARTWORK_MAX_POLLS,
  shouldPollCanonicalSceneArtwork,
  useCanonicalSceneArtwork,
} from '../useCanonicalSceneArtwork';
import { getCanonicalScene } from '../../platform/velvet/canonicalScenesSdk';

vi.mock('../../platform/velvet/canonicalScenesSdk', () => ({
  getCanonicalScene: vi.fn(),
  resolveCanonicalSceneAlias: vi.fn(),
}));

describe('useCanonicalSceneArtwork', () => {
  it('stops polling a stuck artwork job after the bounded attempt budget', () => {
    expect(shouldPollCanonicalSceneArtwork('pending', CANONICAL_ARTWORK_MAX_POLLS - 1)).toBe(true);
    expect(shouldPollCanonicalSceneArtwork('running', CANONICAL_ARTWORK_MAX_POLLS)).toBe(false);
  });

  it('polls bounded shared state until pending artwork becomes ready', async () => {
    vi.mocked(getCanonicalScene)
      .mockResolvedValueOnce({ artworkState: 'pending', artworkUrl: '' } as never)
      .mockResolvedValueOnce({ artworkState: 'ready', artworkUrl: '/authorized/art.jpg' } as never);
    // Fake timers step to just before and just after the one-second poll, so a change to the
    // interval fails here. Time moves only when the test advances it.
    vi.useFakeTimers();
    try {
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      const wrapper = ({ children }: { children: React.ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      );
      const { result } = renderHook(
        () => useCanonicalSceneArtwork('00000000-0000-4000-8000-000000000042'),
        { wrapper }
      );
      const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

      await advance(0);
      expect(getCanonicalScene).toHaveBeenCalledTimes(1);
      expect(result.current).toBe('');
      await advance(999);
      expect(getCanonicalScene).toHaveBeenCalledTimes(1);
      await advance(1);
      expect(getCanonicalScene).toHaveBeenCalledTimes(2);
      await vi.waitFor(() => expect(result.current).toBe('/authorized/art.jpg'));
      // Ready artwork stops the poll.
      await advance(5_000);
      expect(getCanonicalScene).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});
