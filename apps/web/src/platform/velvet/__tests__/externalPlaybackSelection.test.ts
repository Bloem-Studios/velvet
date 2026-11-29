// @vitest-environment node
import { expect, it } from 'vitest';
import {
  externalPlaybackXRMode,
  isFlatPlaybackPresentation,
  selectCanonicalPlayback,
} from '../canonicalPlaybackSelection';

it('defaults a flat surface to the available 2D file and keeps VR selectable', () => {
  const playbackOption = (id: string, kind: string, projection: string) => ({
    edition: { id: 'edition' },
    presentation: { kind, projection, stereoLayout: 'mono' },
    rendition: { id, availability: [{ available: true }] },
  });
  const options = [
    playbackOption('vr', 'vr180', 'equirectangular_180'),
    playbackOption('flat', 'flat', 'flat'),
  ] as Parameters<typeof selectCanonicalPlayback>[0];

  expect(isFlatPlaybackPresentation(options[0].presentation)).toBe(false);
  expect(isFlatPlaybackPresentation(options[1].presentation)).toBe(true);
  expect(selectCanonicalPlayback(options, undefined, 'flat')?.rendition.id).toBe('flat');
  expect(selectCanonicalPlayback(options, undefined, 'immersive')?.rendition.id).toBe('vr');
  expect(selectCanonicalPlayback(options, 'vr', 'flat')?.rendition.id).toBe('vr');
});

it('uses native stereo capability for flat 3D theater as well as VR scenes', () => {
  expect(externalPlaybackXRMode({ kind: 'flat', stereoLayout: 'mono' })).toBe('theater');
  expect(externalPlaybackXRMode({ kind: 'flat', stereoLayout: 'side_by_side' })).toBe('immersive');
  expect(externalPlaybackXRMode({ kind: 'flat', stereoLayout: 'top_bottom' })).toBe('immersive');
  expect(externalPlaybackXRMode({ kind: 'vr180', stereoLayout: 'mono' })).toBe('immersive');
});
