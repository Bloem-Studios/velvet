/** Which eye of a stereo-packed frame a flat display shows, and where that eye is in the frame. */
export interface PackedEye {
  stereoLayout: 'side_by_side' | 'top_bottom';
  /** Index of the shown eye in the packed frame: 0 is the left or top half. */
  index: 0 | 1;
}

export interface FrameRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/**
 * The eye a flat display shows of a stereo-packed frame: the left eye, which
 * is the second half when the eyes are stored right first. Mono and unknown layouts have none, so
 * they stay whole.
 */
export const packedEye = (
  source: { stereoLayout?: string; eyeOrder?: string } | undefined
): PackedEye | undefined => {
  const layout = source?.stereoLayout;
  if (layout !== 'side_by_side' && layout !== 'top_bottom') return undefined;
  return { stereoLayout: layout, index: source?.eyeOrder === 'right_first' ? 1 : 0 };
};

/**
 * The half of each stereo-packed sprite cell a player's seek thumbnails show for the presentation
 * it plays: the half the player itself draws. Its VR180 viewer and its flat left-eye crop both
 * sample the first half of the frame whatever the eye order (utils/vrProjection.ts), so the
 * thumbnails show the first half too. A VR device and a headset (immersive) view keep both eyes.
 */
export const playerThumbnailEye = (
  presentation: { viewMode?: string; stereoLayout?: string; eyeOrder?: string } | undefined,
  display: { vrDevice?: boolean } = {}
): PackedEye | undefined => {
  if (display.vrDevice || presentation?.viewMode === 'immersive') return undefined;
  const eye = packedEye(presentation);
  return eye && { stereoLayout: eye.stereoLayout, index: 0 };
};

/** The part of a stereo-packed cell that holds one eye; a cell too small to split stays whole. */
export const oneEyeRect = (rect: FrameRect, eye: PackedEye | undefined): FrameRect => {
  if (!eye) return rect;
  if (eye.stereoLayout === 'side_by_side') {
    const width = Math.floor(rect.width / 2);
    if (width < 1) return rect;
    return { ...rect, x: rect.x + eye.index * (rect.width - width), width };
  }
  const height = Math.floor(rect.height / 2);
  if (height < 1) return rect;
  return { ...rect, y: rect.y + eye.index * (rect.height - height), height };
};

const XYWH_FRAGMENT =
  /#xywh=(?:pixel:)?[ \t]*(\d+)[ \t]*,[ \t]*(\d+)[ \t]*,[ \t]*(\d+)[ \t]*,[ \t]*(\d+)[ \t]*(\r?)$/;

/**
 * Rewrites a thumbnail track's sprite cues (`url#xywh=x,y,w,h`) to one eye of each stereo-packed
 * cell, so the thumbnail has that eye's aspect. Generated sprites stay as they are. Cues without
 * pixel coordinates, and every cue of a mono track, are left alone.
 */
export const oneEyeThumbnailVtt = (vtt: string, eye: PackedEye | undefined): string => {
  if (!eye) return vtt;
  return vtt
    .split('\n')
    .map((line) =>
      line.replace(XYWH_FRAGMENT, (_match, x, y, width, height, carriageReturn) => {
        const rect = oneEyeRect(
          { x: Number(x), y: Number(y), width: Number(width), height: Number(height) },
          eye
        );
        return `#xywh=${rect.x},${rect.y},${rect.width},${rect.height}${carriageReturn}`;
      })
    )
    .join('\n');
};
