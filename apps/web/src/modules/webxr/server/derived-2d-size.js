/**
 * The derived 2D picture Core delivers for a one-eye (DeoVR `mono`) rung, computed exactly as Core
 * does (apps/server/internal/transcode/derived_eye.go: Derived2DFrameSize, ScaleDecreaseSize,
 * Derived2DOutputSize), so the video JSON advertises the picture Core produces and checks.
 * Both sides are checked against one table of sources (derived_size_test.go and
 * derived-2d-size.test.js). The eye is a standard half of the frame, as Core stores it.
 */

const lower = (value) =>
  String(value || '')
    .trim()
    .toLowerCase();

// Whether a stored eye region lies in the frame and is not empty (transcode.EyeRegion.Valid).
const validRegion = (region) =>
  Boolean(region) &&
  region.u >= 0 &&
  region.v >= 0 &&
  region.width > 0 &&
  region.height > 0 &&
  region.u + region.width <= 1.000001 &&
  region.v + region.height <= 1.000001;

// A fraction as Core's crop prints it (%.6f).
const sixDigits = (value) => Number(Number(value).toFixed(6));

/**
 * The frame Core's derived 2D filter outputs: the eye crop, then v360's flat output, twice as wide
 * for a half equirectangular (180 degree) eye. The crop is the presentation's stored eye region
 * (`rendering.leftEyeRegion`, which Core keeps for DeoVR's one-eye picture) cropped as Core does
 * (trunc(iw*W/2)*2 x trunc(ih*H/2)*2, the fraction as Core prints it), or a standard half when there
 * is no valid region. Null for a layout or projection Core cannot derive.
 */
export function derived2DFrameSize(width, height, layout, projection, eyeRegion = null) {
  if (!(width > 0 && height > 0)) return null;
  const even = (value) => Math.trunc(value / 2) * 2;
  const stereo = ['side_by_side', 'sbs', 'top_bottom', 'over_under'].includes(lower(layout));
  let cropWidth;
  let cropHeight;
  switch (stereo && validRegion(eyeRegion) ? 'region' : lower(layout)) {
    case 'region':
      cropWidth = even(width * sixDigits(eyeRegion.width));
      cropHeight = even(height * sixDigits(eyeRegion.height));
      break;
    case 'side_by_side':
    case 'sbs':
      cropWidth = even(width * 0.5);
      cropHeight = even(height);
      break;
    case 'top_bottom':
    case 'over_under':
      cropWidth = even(width);
      cropHeight = even(height * 0.5);
      break;
    case 'mono':
    case '':
      cropWidth = width;
      cropHeight = height;
      break;
    default:
      return null;
  }
  if (!(cropWidth > 0 && cropHeight > 0)) return null;
  switch (lower(projection)) {
    case 'rectilinear':
    case '':
    case 'equirectangular':
    case 'equirectangular_360':
      return { width: cropWidth, height: cropHeight };
    case 'equirectangular_180':
      return { width: 2 * cropWidth, height: cropHeight };
    default:
      return null;
  }
}

/**
 * FFmpeg's scale size for w='min(iw,boxW)', h='min(ih,boxH)', force_original_aspect_ratio=decrease,
 * force_divisible_by=2 (ff_scale_adjust_dimensions; av_rescale rounds to the nearest).
 */
export function scaleDecreaseSize(inputWidth, inputHeight, boxWidth, boxHeight) {
  if (!(inputWidth >= 1 && inputHeight >= 1 && boxWidth >= 1 && boxHeight >= 1)) return null;
  const divisor = 2;
  const rescale = (a, b, c) => Math.floor((a * b + Math.floor(c / 2)) / c);
  let width = Math.min(inputWidth, boxWidth);
  let height = Math.min(inputHeight, boxHeight);
  const fitWidth = rescale(height, inputWidth, inputHeight * divisor) * divisor;
  const fitHeight = rescale(width, inputHeight, inputWidth * divisor) * divisor;
  width = Math.min(fitWidth, width);
  height = Math.min(fitHeight, height);
  return {
    width: Math.floor(width / divisor) * divisor,
    height: Math.floor(height / divisor) * divisor,
  };
}

/** The picture Core produces and expects: the fixed point of scaleDecreaseSize from its box. */
export function derived2DOutputSize(frameWidth, frameHeight, boxWidth, boxHeight) {
  let size = scaleDecreaseSize(frameWidth, frameHeight, boxWidth, boxHeight);
  for (let step = 0; size && step < 8; step += 1) {
    const next = scaleDecreaseSize(frameWidth, frameHeight, size.width, size.height);
    if (next.width === size.width && next.height === size.height) break;
    size = next;
  }
  return size;
}

/**
 * The picture an ordinary conversion produces in a box, computed as Core does
 * (transcode.Resolve): one scale for both sides, min(1, boxW/w, boxH/h), each
 * side floored and made even. A source within the box keeps its size (a copy).
 * Checked against Core's conversionSizeContract (conversion_size_test.go).
 */
export function conversionSize(width, height, boxWidth, boxHeight) {
  if (!(width > 0 && height > 0)) return null;
  const scale = Math.min(1, Math.min(boxWidth / width, boxHeight / height));
  const even = (value) => value - (value % 2);
  return { width: even(Math.floor(width * scale)), height: even(Math.floor(height * scale)) };
}
