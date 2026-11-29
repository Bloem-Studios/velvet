import { describe, expect, it } from 'vitest';

import {
  oneEyeCropStyle,
  selectScenePreview,
  type ScenePreviewFields,
} from '../scenePreviewSelection';

const previewUrl = '/api/v1/libraries/library-1/generated-assets/preview-1/content';
const stereoUrl = '/api/v1/libraries/library-1/generated-assets/stereo-1/content';

const flat: ScenePreviewFields = {
  libraryId: 'library-1',
  previewState: 'ready',
  previewUrl,
  previewSource: { projection: 'rectilinear', stereoLayout: 'mono', eyeOrder: 'not_applicable' },
};
const sbsWithoutStereo: ScenePreviewFields = {
  ...flat,
  previewSource: {
    projection: 'equirectangular_180',
    stereoLayout: 'side_by_side',
    eyeOrder: 'left_first',
  },
};
const stereoReady: ScenePreviewFields = {
  ...sbsWithoutStereo,
  stereoPreviewState: 'ready',
  stereoPreviewUrl: stereoUrl,
  stereoPreview: {
    packing: 'side_by_side',
    crop: 'centre',
    eyeWidth: 480,
    eyeHeight: 480,
    cropDegrees: 90,
    sourceProjection: 'equirectangular_180',
    sourceStereoLayout: 'side_by_side',
  },
};

describe('selectScenePreview', () => {
  it('plays a flat or mono scene preview as it is', () => {
    expect(selectScenePreview(flat)).toEqual({ kind: 'flat', url: previewUrl });
    expect(selectScenePreview({ ...flat, previewSource: undefined })).toEqual({
      kind: 'flat',
      url: previewUrl,
    });
    expect(
      selectScenePreview({
        ...flat,
        previewSource: {
          projection: 'equirectangular_360',
          stereoLayout: 'mono',
          eyeOrder: 'not_applicable',
        },
      })
    ).toEqual({ kind: 'flat', url: previewUrl });
  });

  it("can still play a 3D film's whole-eye stereo clip when the ordinary preview is missing", () => {
    const film: ScenePreviewFields = {
      ...stereoReady,
      previewSource: {
        projection: 'rectilinear',
        stereoLayout: 'side_by_side',
        eyeOrder: 'left_first',
      },
      stereoPreview: {
        packing: 'side_by_side',
        crop: 'full_eye',
        eyeWidth: 480,
        eyeHeight: 270,
        sourceProjection: 'rectilinear',
        sourceStereoLayout: 'side_by_side',
      },
    };
    expect(selectScenePreview({ ...film, previewState: 'missing' })).toEqual({
      kind: 'one-eye',
      url: stereoUrl,
      clip: 'stereo',
      eye: { stereoLayout: 'side_by_side', index: 0 },
    });
    expect(selectScenePreview(film, 'stereo')).toMatchObject({ eyeWidth: 480, eyeHeight: 270 });
    // Two 16:9 eyes side by side fill a 16:9 card exactly with the left one.
    expect(
      oneEyeCropStyle(
        { width: 960, height: 270 },
        { width: 320, height: 180 },
        { stereoLayout: 'side_by_side', index: 0 }
      )
    ).toEqual({ width: '200%', height: '100%', left: '0%', top: '0%' });
  });

  it('plays the stereo clip whole on a stereo display', () => {
    expect(selectScenePreview(stereoReady, 'stereo')).toEqual({
      kind: 'stereo',
      url: stereoUrl,
      eyeWidth: 480,
      eyeHeight: 480,
    });
  });

  it("crops today's clip to its left eye while the stereo clip is not ready", () => {
    for (const state of ['pending', 'running', 'failed', 'stale', 'missing'] as const) {
      expect(selectScenePreview({ ...stereoReady, stereoPreviewState: state })).toEqual({
        kind: 'one-eye',
        url: previewUrl,
        clip: 'preview',
        eye: { stereoLayout: 'side_by_side', index: 0 },
      });
    }
    expect(selectScenePreview(sbsWithoutStereo, 'stereo')).toMatchObject({
      kind: 'one-eye',
      clip: 'preview',
    });
    expect(
      selectScenePreview({
        ...flat,
        previewSource: {
          projection: 'equirectangular_360',
          stereoLayout: 'top_bottom',
          eyeOrder: 'right_first',
        },
      })
    ).toEqual({
      kind: 'one-eye',
      url: previewUrl,
      clip: 'preview',
      eye: { stereoLayout: 'top_bottom', index: 1 },
    });
  });

  it('never plays a clip from another library or outside generated content', () => {
    expect(
      selectScenePreview({
        ...stereoReady,
        stereoPreviewUrl: '/api/v1/libraries/other/generated-assets/stereo-1/content',
      })
    ).toMatchObject({ clip: 'preview' });
    expect(
      selectScenePreview({ ...flat, previewUrl: 'https://example.invalid/scene.mp4' })
    ).toEqual({ kind: 'none' });
    expect(selectScenePreview({ ...flat, previewState: 'pending' })).toEqual({ kind: 'none' });
  });
});

describe('oneEyeCropStyle', () => {
  const card = { width: 320, height: 180 };

  it('covers a 16:9 card with the left square eye of a side-by-side clip', () => {
    // 960x480 holds two 480 px eyes; each covers the card at its width, overflowing vertically.
    expect(
      oneEyeCropStyle({ width: 960, height: 480 }, card, {
        stereoLayout: 'side_by_side',
        index: 0,
      })
    ).toEqual({ width: '200%', height: '177.778%', left: '0%', top: '-38.889%' });
  });

  it('moves the right eye of a side-by-side clip into the card', () => {
    expect(
      oneEyeCropStyle({ width: 960, height: 480 }, card, {
        stereoLayout: 'side_by_side',
        index: 1,
      })
    ).toMatchObject({ width: '200%', left: '-100%' });
  });

  it('centres a wide 360 eye horizontally', () => {
    // A 360 eye is 2:1, wider than the card: it fills the height and overflows across.
    expect(
      oneEyeCropStyle({ width: 640, height: 160 }, card, { stereoLayout: 'side_by_side', index: 0 })
    ).toEqual({ width: '225%', height: '100%', left: '-6.25%', top: '0%' });
  });

  it('takes the top or bottom eye of an over-under clip', () => {
    // 180 over-under: two square eyes stacked.
    expect(
      oneEyeCropStyle({ width: 160, height: 320 }, card, { stereoLayout: 'top_bottom', index: 0 })
    ).toEqual({ width: '100%', height: '355.556%', left: '0%', top: '-38.889%' });
    expect(
      oneEyeCropStyle({ width: 160, height: 320 }, card, { stereoLayout: 'top_bottom', index: 1 })
    ).toMatchObject({ top: '-216.667%' });
  });

  it('waits for the video and container sizes', () => {
    expect(
      oneEyeCropStyle({ width: 0, height: 0 }, card, { stereoLayout: 'side_by_side', index: 0 })
    ).toBeUndefined();
  });
});
