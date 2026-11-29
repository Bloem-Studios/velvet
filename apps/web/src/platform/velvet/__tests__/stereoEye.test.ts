import { describe, expect, it } from 'vitest';

import { oneEyeRect, oneEyeThumbnailVtt, packedEye, playerThumbnailEye } from '../stereoEye';

const track = [
  'WEBVTT',
  '',
  '00:00:00.000 --> 00:00:10.000',
  '/api/v1/libraries/l/generated-assets/sprite/content#xywh=0,0,320,160',
  '',
  '00:00:10.000 --> 00:00:20.000',
  '/api/v1/libraries/l/generated-assets/sprite/content#xywh=320,160,320,160',
  '',
].join('\n');

describe('packedEye', () => {
  it.each([
    [
      { stereoLayout: 'side_by_side', eyeOrder: 'unspecified' },
      { stereoLayout: 'side_by_side', index: 0 },
    ],
    [
      { stereoLayout: 'side_by_side', eyeOrder: 'left_first' },
      { stereoLayout: 'side_by_side', index: 0 },
    ],
    [
      { stereoLayout: 'side_by_side', eyeOrder: 'right_first' },
      { stereoLayout: 'side_by_side', index: 1 },
    ],
    [{ stereoLayout: 'top_bottom' }, { stereoLayout: 'top_bottom', index: 0 }],
    [
      { stereoLayout: 'top_bottom', eyeOrder: 'right_first' },
      { stereoLayout: 'top_bottom', index: 1 },
    ],
  ])('shows one eye of a stereo-packed frame %o', (source, eye) => {
    expect(packedEye(source)).toEqual(eye);
  });

  it.each([undefined, { stereoLayout: 'mono' }, { stereoLayout: '' }, { stereoLayout: 'cubemap' }])(
    'leaves a mono or unknown layout whole (%o)',
    (source) => {
      expect(packedEye(source)).toBeUndefined();
    }
  );
});

describe('playerThumbnailEye', () => {
  it('crops a packed presentation shown flat, by the browser or derived by the server', () => {
    for (const viewMode of ['viewport_2d', 'derived_2d', 'native', undefined]) {
      expect(
        playerThumbnailEye({ viewMode, stereoLayout: 'side_by_side', eyeOrder: 'unspecified' })
      ).toEqual({
        stereoLayout: 'side_by_side',
        index: 0,
      });
    }
  });

  it('shows the half the player draws, the first, even for eyes stored right first', () => {
    for (const stereoLayout of ['side_by_side', 'top_bottom'] as const) {
      expect(
        playerThumbnailEye({ viewMode: 'viewport_2d', stereoLayout, eyeOrder: 'right_first' })
      ).toEqual({ stereoLayout, index: 0 });
    }
  });

  it('keeps both eyes on a VR device', () => {
    expect(
      playerThumbnailEye(
        { viewMode: 'viewport_2d', stereoLayout: 'side_by_side', eyeOrder: 'left_first' },
        { vrDevice: true }
      )
    ).toBeUndefined();
  });

  it('keeps both eyes in a headset (immersive) view', () => {
    expect(
      playerThumbnailEye({
        viewMode: 'immersive',
        stereoLayout: 'side_by_side',
        eyeOrder: 'left_first',
      })
    ).toBeUndefined();
  });
});

describe('oneEyeRect', () => {
  const cell = { x: 320, y: 160, width: 320, height: 160 };
  it('halves the width of a side-by-side cell and offsets the second eye', () => {
    expect(oneEyeRect(cell, { stereoLayout: 'side_by_side', index: 0 })).toEqual({
      x: 320,
      y: 160,
      width: 160,
      height: 160,
    });
    expect(oneEyeRect(cell, { stereoLayout: 'side_by_side', index: 1 })).toEqual({
      x: 480,
      y: 160,
      width: 160,
      height: 160,
    });
  });

  it('halves the height of a top/bottom cell and offsets the second eye', () => {
    expect(oneEyeRect(cell, { stereoLayout: 'top_bottom', index: 0 })).toEqual({
      x: 320,
      y: 160,
      width: 320,
      height: 80,
    });
    expect(oneEyeRect(cell, { stereoLayout: 'top_bottom', index: 1 })).toEqual({
      x: 320,
      y: 240,
      width: 320,
      height: 80,
    });
  });

  it('leaves a cell too small to split, and a mono cell, whole', () => {
    const tiny = { x: 0, y: 0, width: 1, height: 1 };
    expect(oneEyeRect(tiny, { stereoLayout: 'side_by_side', index: 1 })).toEqual(tiny);
    expect(oneEyeRect(cell, undefined)).toEqual(cell);
  });
});

describe('oneEyeThumbnailVtt', () => {
  it('rewrites each side-by-side cue to the first eye', () => {
    expect(oneEyeThumbnailVtt(track, { stereoLayout: 'side_by_side', index: 0 })).toBe(
      track
        .replace('#xywh=0,0,320,160', '#xywh=0,0,160,160')
        .replace('#xywh=320,160,320,160', '#xywh=320,160,160,160')
    );
  });

  it('rewrites each side-by-side cue to the second eye', () => {
    expect(oneEyeThumbnailVtt(track, { stereoLayout: 'side_by_side', index: 1 })).toBe(
      track
        .replace('#xywh=0,0,320,160', '#xywh=160,0,160,160')
        .replace('#xywh=320,160,320,160', '#xywh=480,160,160,160')
    );
  });

  it('rewrites each top/bottom cue to the top or bottom eye', () => {
    expect(oneEyeThumbnailVtt(track, { stereoLayout: 'top_bottom', index: 0 })).toBe(
      track
        .replace('#xywh=0,0,320,160', '#xywh=0,0,320,80')
        .replace('#xywh=320,160,320,160', '#xywh=320,160,320,80')
    );
    expect(oneEyeThumbnailVtt(track, { stereoLayout: 'top_bottom', index: 1 })).toBe(
      track
        .replace('#xywh=0,0,320,160', '#xywh=0,80,320,80')
        .replace('#xywh=320,160,320,160', '#xywh=320,240,320,80')
    );
  });

  it('reads an #xywh written with spaces or a pixel unit', () => {
    const spaced = 'WEBVTT\n\n00:00.000 --> 00:10.000\nsprite.jpg#xywh= 0 , 0 ,320, 160 \r\n';
    expect(oneEyeThumbnailVtt(spaced, { stereoLayout: 'side_by_side', index: 1 })).toBe(
      'WEBVTT\n\n00:00.000 --> 00:10.000\nsprite.jpg#xywh=160,0,160,160\r\n'
    );
    const pixel = 'WEBVTT\n\n00:00.000 --> 00:10.000\nsprite.jpg#xywh=pixel:0,0,320,160\n';
    expect(oneEyeThumbnailVtt(pixel, { stereoLayout: 'side_by_side', index: 0 })).toBe(
      'WEBVTT\n\n00:00.000 --> 00:10.000\nsprite.jpg#xywh=0,0,160,160\n'
    );
  });

  it('leaves a cue without #xywh alone', () => {
    const whole = 'WEBVTT\n\n00:00.000 --> 00:10.000\n/thumbs/frame-1.jpg\n';
    expect(oneEyeThumbnailVtt(whole, { stereoLayout: 'side_by_side', index: 0 })).toBe(whole);
  });

  it('leaves a mono scene unchanged', () => {
    expect(oneEyeThumbnailVtt(track, undefined)).toBe(track);
    expect(oneEyeThumbnailVtt(track, packedEye({ stereoLayout: 'mono' }))).toBe(track);
  });
});
