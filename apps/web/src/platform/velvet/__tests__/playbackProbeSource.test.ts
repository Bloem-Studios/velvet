import { beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({ getCanonicalScene: vi.fn() }));
vi.mock('../canonicalScenesSdk', () => ({ getCanonicalScene: mocks.getCanonicalScene }));

import {
  resetPlaybackProbeSourcesForTest,
  resolvePlaybackProbeSource,
} from '../playbackProbeSource';

const sceneId = '00000000-0000-4000-8000-000000000001';
const rendition = (id: string, width: number) => ({
  id,
  videoCodec: 'hevc',
  width,
  height: width / 2,
  availability: [{ available: true }],
});
const scene = {
  editions: [
    {
      id: 'edition',
      presentations: [
        {
          id: 'flat',
          kind: 'flat',
          projection: 'rectilinear',
          stereoLayout: 'mono',
          renditions: [rendition('flat-1080', 1920)],
        },
        {
          id: 'vr',
          kind: 'vr180',
          projection: 'equirectangular_180',
          stereoLayout: 'side_by_side',
          renditions: [rendition('vr-8k', 8192)],
        },
      ],
    },
  ],
};

describe('resolvePlaybackProbeSource', () => {
  beforeEach(() => {
    resetPlaybackProbeSourcesForTest();
    mocks.getCanonicalScene.mockReset().mockResolvedValue(scene);
  });

  it('finds the requested rendition, once per scene', async () => {
    const first = await resolvePlaybackProbeSource(sceneId, { renditionId: 'vr-8k' });
    const second = await resolvePlaybackProbeSource(sceneId, { renditionId: 'flat-1080' });
    expect(first?.rendition.id).toBe('vr-8k');
    expect(first?.presentation.projection).toBe('equirectangular_180');
    expect(second?.rendition.id).toBe('flat-1080');
    expect(mocks.getCanonicalScene).toHaveBeenCalledTimes(1);
  });

  it('chooses by the surface preference without a rendition', async () => {
    expect(
      (await resolvePlaybackProbeSource(sceneId, { preference: 'immersive' }))?.rendition.id
    ).toBe('vr-8k');
  });

  it('gives up quietly for an alias or an unreadable scene', async () => {
    expect(await resolvePlaybackProbeSource('stash-42')).toBeUndefined();
    mocks.getCanonicalScene.mockRejectedValueOnce(new Error('offline'));
    resetPlaybackProbeSourcesForTest();
    expect(await resolvePlaybackProbeSource(sceneId)).toBeUndefined();
  });
});
