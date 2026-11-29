// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest';

const vidstackModule = vi.hoisted(() => ({ loads: 0 }));

vi.mock('../VidstackVideoPlayer', () => {
  vidstackModule.loads += 1;
  return { default: () => null };
});

vi.mock('../ConditionalVideoPlayer', () => ({ default: () => null }));

import {
  loadConditionalVideoPlayer,
  loadVidstackVideoPlayer,
  prefetchPlaybackPlayer,
  resetPlayerChunksForTests,
} from '../playerChunks';

describe('player chunk loading', () => {
  beforeEach(() => {
    resetPlayerChunksForTests();
  });

  it('shares one in-flight import between prefetch and the lazy player', async () => {
    prefetchPlaybackPlayer();
    const first = loadVidstackVideoPlayer();
    const second = loadVidstackVideoPlayer();

    expect(first).toBe(second);
    await expect(first).resolves.toHaveProperty('default');
    expect(vidstackModule.loads).toBe(1);
  });

  it('loads the conditional player for the mini player on demand', async () => {
    await expect(loadConditionalVideoPlayer()).resolves.toHaveProperty('default');
  });

  it('never throws from a prefetch', () => {
    expect(() => prefetchPlaybackPlayer()).not.toThrow();
  });
});
