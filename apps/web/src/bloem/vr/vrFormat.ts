import { t } from '@lingui/core/macro';

import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

// Bloem: a VR scene's format in words, for the card chip and the VR library's format filter.
// Projection: equirectangular_180 is 180°, equirectangular_360 and cubemap_360 are 360°,
// fisheye_<n> is "Fisheye <n>°", anything else says nothing. Stereo layout: side_by_side is SBS,
// top_bottom is TB, anything else says nothing. The projection is the card rendition's, else the
// first presentation format's; the stereo layout is that of the first format with the chosen
// projection (the card rendition carries none).

export type VrFormatItem = Partial<
  Pick<CanonicalSceneListItem, 'cardRendition' | 'projections' | 'presentationFormats'>
>;

/** The format filter's choices, besides All. */
export type VrFormat = '180' | '360' | 'fisheye';

export const VR_FORMATS: readonly VrFormat[] = ['180', '360', 'fisheye'];

const FISHEYE = /^fisheye_(\d+)$/;

const projectionFormat = (projection: string): VrFormat | undefined => {
  if (projection === 'equirectangular_180') return '180';
  if (projection === 'equirectangular_360' || projection === 'cubemap_360') return '360';
  if (FISHEYE.test(projection)) return 'fisheye';
  return undefined;
};

export interface VrFormatParts {
  /** "180°", "360°" or "Fisheye 200°"; absent when the projection is none of those. */
  projection?: string;
  /** True when the projection is a fisheye lens. */
  fisheye: boolean;
  /** "SBS" or "TB"; absent for mono and unknown layouts. */
  stereo?: string;
}

export const vrFormatParts = (item: VrFormatItem): VrFormatParts => {
  const formats = item.presentationFormats ?? [];
  const projection = item.cardRendition?.projection ?? formats[0]?.projection ?? '';
  const stereoLayout = formats.find((format) => format.projection === projection)?.stereoLayout;
  const lens = FISHEYE.exec(projection)?.[1];
  const kind = projectionFormat(projection);
  return {
    projection: lens ? t`Fisheye ${lens}°` : kind ? `${kind}°` : undefined,
    fisheye: Boolean(lens),
    stereo:
      stereoLayout === 'side_by_side' ? t`SBS` : stereoLayout === 'top_bottom' ? t`TB` : undefined,
  };
};

const joinParts = (parts: Array<string | undefined>): string =>
  parts.filter((part): part is string => Boolean(part)).join(' · ');

/** The whole format, for example "180° · SBS", "Fisheye 200°"; empty when there is nothing to say. */
export const vrFormatLabel = (item: VrFormatItem): string => {
  const { projection, stereo } = vrFormatParts(item);
  return joinParts([projection, stereo]);
};

/**
 * What the card chip shows beside upstream's VR badge, which already gives the angle ("180°",
 * "200°"): "Fisheye" for a fisheye lens and the stereo layout. Empty when the badge says it all.
 */
export const vrFormatChipText = (item: VrFormatItem): string => {
  const { fisheye, stereo } = vrFormatParts(item);
  return joinParts([fisheye ? t`Fisheye` : undefined, stereo]);
};

/** True when any of the scene's projections (card rendition, list, formats) is of `format`. */
export const sceneHasVrFormat = (item: VrFormatItem, format: VrFormat): boolean =>
  [
    item.cardRendition?.projection,
    ...(item.projections ?? []),
    ...(item.presentationFormats ?? []).map((presentation) => presentation.projection),
  ].some((projection) => projection !== undefined && projectionFormat(projection) === format);
