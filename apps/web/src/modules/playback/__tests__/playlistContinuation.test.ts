import { describe, expect, it, vi } from 'vitest';

import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';
import { resolvePlaylistContinuationItems } from '../playlistContinuation';

describe('playlist canonical continuation', () => {
  it('distinguishes deleted aliases from temporary unavailability', async () => {
    const resolveAlias = vi
      .fn()
      .mockResolvedValueOnce('canonical-1')
      .mockRejectedValueOnce(new VelvetSdkError('missing', 'scene_alias_not_found'))
      .mockRejectedValueOnce(new Error('offline'));

    await expect(
      resolvePlaylistContinuationItems(
        [{ sceneId: '1' }, { sceneId: '2' }, { sceneId: '3' }],
        resolveAlias
      )
    ).resolves.toEqual([
      { sourceSceneId: '1', canonicalSceneId: 'canonical-1', availability: 'available' },
      { sourceSceneId: '2', canonicalSceneId: '2', availability: 'deleted' },
      { sourceSceneId: '3', canonicalSceneId: '3', availability: 'unavailable' },
    ]);
  });

  it('bounds concurrent alias resolution', async () => {
    let active = 0;
    let peak = 0;
    const resolveAlias = vi.fn(async (_namespace: string, id: string) => {
      active += 1;
      peak = Math.max(peak, active);
      await Promise.resolve();
      active -= 1;
      return `canonical-${id}`;
    });

    await resolvePlaylistContinuationItems(
      Array.from({ length: 25 }, (_, index) => ({ sceneId: String(index) })),
      resolveAlias
    );

    expect(peak).toBeLessThanOrEqual(8);
  });
});
