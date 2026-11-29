import { plural, t } from '@lingui/core/macro';
import { getFormattingLocale } from '../../i18n/formattingLocale';
import type {
  HardwareStallEvent,
  HardwareStallMedia,
  PausedHardwareDevice,
} from '../velvet/generated';

/** A clock time in the viewer's language, or the raw value when it is not a date. */
export const formatStallTime = (value: string): string => {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? value
    : date.toLocaleTimeString(getFormattingLocale(), { hour: 'numeric', minute: '2-digit' });
};

const formatStallDuration = (seconds: number): string =>
  seconds >= 120 && seconds % 60 === 0
    ? plural(seconds / 60, { one: '# minute', other: '# minutes' })
    : plural(seconds, { one: '# second', other: '# seconds' });

const CODEC_NAMES: Record<string, string> = {
  hevc: 'HEVC',
  h264: 'H.264',
  av1: 'AV1',
  vp9: 'VP9',
  vp8: 'VP8',
  mpeg2video: 'MPEG-2',
  mpeg4: 'MPEG-4',
  prores: 'ProRes',
};

/** The frame size as people say it: 8K, 6K, 5K, 4K, else its height (1080p). */
const resolutionLabel = ({ width = 0, height = 0 }: HardwareStallMedia): string => {
  const longest = Math.max(width, height);
  if (longest >= 7600) return '8K';
  if (longest >= 5700) return '6K';
  if (longest >= 5000) return '5K';
  if (longest >= 3800) return '4K';
  const short = width > 0 && height > 0 ? Math.min(width, height) : height;
  return short > 0 ? `${short}p` : '';
};

/**
 * The work that stalled, as a noun phrase. A stereo preview is always made from a VR video, so
 * it says so here and the media label leaves VR out.
 */
const stallWork = (operation: string | undefined): string => {
  switch (operation) {
    case 'stereo_preview':
      return t`a VR preview decode`;
    case 'preview':
      return t`a preview decode`;
    case 'sprite':
      return t`a seek-bar image decode`;
    case 'thumbnail':
      return t`a thumbnail decode`;
    case 'fingerprint':
      return t`a fingerprint decode`;
    case 'seek_video':
      return t`a seek video decode`;
    case 'playback_transcode':
      return t`a playback transcode`;
    default:
      return t`a GPU decode`;
  }
};

/** What is known of the source, such as "8K HEVC VR"; empty when nothing is known. */
export const stallMediaLabel = (
  media: HardwareStallMedia | undefined,
  operation?: string
): string => {
  if (!media) return '';
  const codec = media.codec ? (CODEC_NAMES[media.codec] ?? media.codec.toUpperCase()) : '';
  const vr = media.vr && operation !== 'stereo_preview' ? 'VR' : '';
  return [resolutionLabel(media), codec, vr].filter(Boolean).join(' ');
};

/**
 * Why a GPU is paused, in plain words: when, what it was doing, on what source, and what tripped
 * it. Vendor-neutral: the server judges every GPU only by its output. A cause the client does not
 * know falls back to the server's own reason.
 */
export const pausedDeviceCause = (device: PausedHardwareDevice): string => {
  const time = formatStallTime(device.cause?.at ?? device.trippedAt);
  const cause: HardwareStallEvent | undefined = device.cause;
  if (!cause) return t`Paused at ${time} after a GPU run stopped responding.`;
  const media = stallMediaLabel(cause.media, cause.operation);
  const work = media ? `${stallWork(cause.operation)} (${media})` : stallWork(cause.operation);
  const duration = cause.stallTimeoutSeconds ? formatStallDuration(cause.stallTimeoutSeconds) : '';
  if (cause.distinctFiles && cause.windowSeconds) {
    // Device evidence: several different files stalled on it, so the GPU is to blame.
    const window = formatStallDuration(cause.windowSeconds);
    return plural(cause.distinctFiles, {
      one: `Paused at ${time} after # different file stopped responding on it within ${window}.`,
      other: `Paused at ${time} after # different files stopped responding on it within ${window}.`,
    });
  }
  switch (cause.trigger) {
    case 'stall_timeout':
      return duration
        ? t`Paused at ${time} after ${work} stopped responding for ${duration}.`
        : t`Paused at ${time} after ${work} stopped responding.`;
    case 'job_deadline':
      return t`Paused at ${time} after ${work} was still stuck when its job's time limit ran out.`;
    case 'probe_timeout':
      return duration
        ? t`Paused at ${time} after a test run of ${work} produced nothing for ${duration}.`
        : t`Paused at ${time} after a test run of ${work} produced nothing.`;
    case 'playback_first_output':
      return duration
        ? t`Paused at ${time} after ${work} wrote no video within ${duration} of starting.`
        : t`Paused at ${time} after ${work} wrote no video after starting.`;
    case 'playback_mid_stream':
      return duration
        ? t`Paused at ${time} after ${work} stopped writing video for ${duration} while someone watched.`
        : t`Paused at ${time} after ${work} stopped writing video while someone watched.`;
    case 'probe_failed':
      return t`Paused at ${time} after a test run of ${work} failed on it.`;
    case 'process_abandoned':
      return t`Paused at ${time} after ${work} stopped responding and could not be stopped.`;
    case 'hardware_decode_error':
      // The GPU reset under the decode, which failed instead of stalling.
      return t`Paused at ${time} after ${work} failed with a GPU error.`;
    default: {
      const reason = cause.reason;
      return reason
        ? t`Paused at ${time}: ${reason}.`
        : t`Paused at ${time} after a GPU run stopped responding.`;
    }
  }
};

/** What runs while the device is paused, and until when. */
export const pausedDeviceFallback = (device: PausedHardwareDevice): string => {
  const until = formatStallTime(device.softwareUntil);
  return t`Until ${until}, its work runs on another healthy GPU, else in software.`;
};

/** The GPU work a quarantined file stalled in, as a short label for the admin list. */
export const quarantineOperationLabel = (operation: string): string => {
  switch (operation) {
    case 'stereo_preview':
      return t`VR preview`;
    case 'preview':
      return t`Preview`;
    case 'sprite':
      return t`Seek-bar images`;
    case 'thumbnail':
      return t`Thumbnail`;
    case 'fingerprint':
      return t`Fingerprint`;
    case 'seek_video':
      return t`Seek video`;
    case 'playback_transcode':
      return t`Playback transcode`;
    case 'transcoded_rendition':
      return t`Rendition`;
    default:
      return operation;
  }
};

/**
 * How a quarantined file's latest GPU run failed, when it was not a stall: a GPU error a reset
 * left behind. Empty for a stall, which the list's heading already describes.
 */
export const quarantineCauseLabel = (trigger: string | undefined): string =>
  trigger === 'hardware_decode_error' ? t`Failed with a GPU error` : '';

/**
 * What a quarantined file is, such as "8K HEVC 8-bit VR". Without media it shows the server's
 * source class as it is.
 */
export const quarantineSourceLabel = (
  media: HardwareStallMedia | undefined,
  sourceClass: string
): string => {
  if (!media) return sourceClass;
  const depth = media.bitDepth ? t`${media.bitDepth}-bit` : '';
  const codec = media.codec ? (CODEC_NAMES[media.codec] ?? media.codec.toUpperCase()) : '';
  const label = [resolutionLabel(media), codec, depth, media.vr ? 'VR' : '']
    .filter(Boolean)
    .join(' ');
  return label || sourceClass;
};
