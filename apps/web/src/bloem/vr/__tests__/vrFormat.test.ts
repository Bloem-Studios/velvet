import { describe, expect, it } from 'vitest';

import { sceneHasVrFormat, vrFormatLabel } from '../vrFormat';

const format = (projection: string, stereoLayout = 'mono') => ({
  projection,
  stereoLayout,
  eyeOrder: 'left_right',
});

describe('vrFormatLabel', () => {
  it('test_vr_format_label_cases', () => {
    // From the first presentation format: projection and stereo layout.
    expect(
      vrFormatLabel({ presentationFormats: [format('equirectangular_180', 'side_by_side')] })
    ).toBe('180° · SBS');
    expect(
      vrFormatLabel({ presentationFormats: [format('equirectangular_360', 'top_bottom')] })
    ).toBe('360° · TB');
    expect(vrFormatLabel({ presentationFormats: [format('cubemap_360', 'top_bottom')] })).toBe(
      '360° · TB'
    );
    expect(vrFormatLabel({ presentationFormats: [format('fisheye_200', 'mono')] })).toBe(
      'Fisheye 200°'
    );
    expect(vrFormatLabel({ presentationFormats: [format('rectilinear', 'mono')] })).toBe('');
    // A stereo layout alone still says so; an unknown one says nothing.
    expect(vrFormatLabel({ presentationFormats: [format('rectilinear', 'side_by_side')] })).toBe(
      'SBS'
    );
    expect(vrFormatLabel({ presentationFormats: [format('equirectangular_180', 'odd')] })).toBe(
      '180°'
    );
    // Nothing to read: nothing to say.
    expect(vrFormatLabel({})).toBe('');
    expect(vrFormatLabel({ presentationFormats: [] })).toBe('');
  });

  it('takes the projection from the card rendition before the formats', () => {
    // The card rendition names the projection; its stereo layout is the format with that projection.
    expect(
      vrFormatLabel({
        cardRendition: { id: 'r', qualityClass: '4k', projection: 'fisheye_190' },
        presentationFormats: [
          format('equirectangular_360', 'top_bottom'),
          format('fisheye_190', 'side_by_side'),
        ],
      })
    ).toBe('Fisheye 190° · SBS');
    expect(
      vrFormatLabel({
        cardRendition: { id: 'r', qualityClass: '4k', projection: 'equirectangular_180' },
      })
    ).toBe('180°');
    expect(
      vrFormatLabel({
        cardRendition: { id: 'r', qualityClass: '1080p', projection: 'rectilinear' },
        presentationFormats: [format('equirectangular_180', 'side_by_side')],
      })
    ).toBe('');
  });
});

describe('sceneHasVrFormat', () => {
  it('keeps a scene when any of its projections is of the format', () => {
    const both = {
      cardRendition: { id: 'r', qualityClass: '4k', projection: 'equirectangular_180' },
      projections: ['equirectangular_180', 'fisheye_200'],
    };
    expect(sceneHasVrFormat(both, '180')).toBe(true);
    expect(sceneHasVrFormat(both, 'fisheye')).toBe(true);
    expect(sceneHasVrFormat(both, '360')).toBe(false);
    expect(sceneHasVrFormat({ presentationFormats: [format('cubemap_360')] }, '360')).toBe(true);
    expect(sceneHasVrFormat({ projections: ['rectilinear'] }, '180')).toBe(false);
    expect(sceneHasVrFormat({}, 'fisheye')).toBe(false);
  });
});
