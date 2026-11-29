// @vitest-environment node
import { describe, expect, it } from 'vitest';

import {
  isFlatPlaybackPresentation,
  presentationPosture,
  readySeekThumbnailUrl,
  rewriteSeekThumbnailVtt,
  sceneUsesEquirectangularViewer,
  sceneVRView,
} from '../canonicalPlaybackSelection';

const option = (
  id: string,
  presentation: { kind: string; projection: string; stereoLayout: string }
) =>
  ({
    edition: { id: 'edition' },
    presentation,
    rendition: { id, availability: [{ available: true }] },
  }) as never;

describe('readySeekThumbnailUrl', () => {
  it('uses a ready scrubber track and ignores a sprite that is still running', () => {
    expect(
      readySeekThumbnailUrl([
        { type: 'sprite', status: 'running', url: '/sprite.jpg' },
        {
          type: 'vtt',
          status: 'ready',
          url: '/api/v1/libraries/library/generated-assets/vtt/content',
        },
      ])
    ).toBe('/api/v1/libraries/library/generated-assets/vtt/content');
    expect(
      readySeekThumbnailUrl([{ type: 'vtt', status: 'pending', url: '/vtt' }])
    ).toBeUndefined();
  });
});

describe('rewriteSeekThumbnailVtt', () => {
  it('resolves a sprite cue against the scrubber track, not the page', () => {
    const vtt = [
      'WEBVTT',
      '',
      '00:00:00.000 --> 00:00:10.000',
      '../c523d51f-dd0b-43f5-a100-f6ca78da03d2/content#xywh=0,0,160,90',
      '',
    ].join('\n');

    expect(
      rewriteSeekThumbnailVtt(
        vtt,
        '/api/v1/libraries/library/generated-assets/0b409079-e636-453b-a385-d67c54c1ebaf/content'
      )
    ).toContain(
      '/api/v1/libraries/library/generated-assets/c523d51f-dd0b-43f5-a100-f6ca78da03d2/content#xywh=0,0,160,90'
    );
  });
});

describe('sceneUsesEquirectangularViewer', () => {
  it('opens the VR viewer for a lone 2:1 frame', () => {
    const vr = option('vr', {
      kind: 'vr',
      projection: 'equirectangular_360',
      stereoLayout: 'mono',
    });
    expect(sceneUsesEquirectangularViewer([vr], vr)).toBe(true);
  });

  it('leaves a scene on its flat version when one exists', () => {
    const flat = option('flat', { kind: 'flat', projection: 'rectilinear', stereoLayout: 'mono' });
    const vr = option('vr', {
      kind: 'vr',
      projection: 'equirectangular_360',
      stereoLayout: 'mono',
    });
    expect(sceneUsesEquirectangularViewer([flat, vr], vr)).toBe(false);
    expect(sceneUsesEquirectangularViewer([flat, vr], flat)).toBe(false);
  });

  it('classifies a 2:1 frame and a flat file from the same posture', () => {
    expect(
      presentationPosture({ kind: 'vr', projection: 'equirectangular_360', stereoLayout: 'mono' })
    ).toBe('equirectangular');
    expect(isFlatPlaybackPresentation({ kind: 'flat', projection: 'rectilinear' })).toBe(true);
    expect(presentationPosture({ kind: 'vr180', projection: 'equirectangular_180' })).toBe('vr180');
  });
});

describe('sceneVRView', () => {
  const vr180 = option('vr180', {
    kind: 'vr180',
    projection: 'equirectangular_180',
    stereoLayout: 'side_by_side',
  });
  const mono360 = option('360', {
    kind: 'vr360',
    projection: 'equirectangular_360',
    stereoLayout: 'mono',
  });
  const flat = option('flat', { kind: 'flat', projection: 'rectilinear', stereoLayout: 'mono' });

  it('opens side-by-side VR180 in the 3D viewer', () => {
    expect(sceneVRView([vr180], vr180)).toEqual({
      vrProjection: 'vr180-sbs-left',
      startInVRView: true,
    });
  });

  it('opens mono 360 in the viewer only when no flat version exists', () => {
    expect(sceneVRView([mono360], mono360)).toEqual({
      vrProjection: 'equirectangular-360',
      startInVRView: true,
    });
    expect(sceneVRView([mono360, flat], mono360)).toEqual({ startInVRView: false });
  });

  it('leaves flat scenes alone', () => {
    expect(sceneVRView([flat], flat)).toEqual({ startInVRView: false });
    expect(sceneVRView([flat], undefined)).toEqual({ startInVRView: false });
  });
});
