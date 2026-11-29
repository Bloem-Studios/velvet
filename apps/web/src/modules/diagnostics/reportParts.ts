import { readDiscreetMode } from '../discreet/discreetMode';
import { snapshotErrors, snapshotLogs, snapshotPlayback } from './diagnosticsLog';
import { ownServerHosts, redactText } from './redact';
import { InvalidPartError, sanitizePart } from './sanitizePart';

/**
 * Builds the five parts of a problem report as the review sheet shows them. Each text
 * part is checked against the shared part schema here, as Core checks it, so View shows exactly
 * the bytes Send would send: typed values only, never free text.
 */

export type ReportPartName = 'device' | 'logs' | 'errors' | 'playback' | 'screenshot';

export const REPORT_PARTS: readonly ReportPartName[] = [
  'device',
  'logs',
  'errors',
  'playback',
  'screenshot',
];

export type TextPartName = Exclude<ReportPartName, 'screenshot'>;

/**
 * Which parts start switched on. Screenshot and playback state start off in discreet mode (a
 * project rule); the person can still switch either on.
 */
export function defaultPartSelection(
  discreet = readDiscreetMode()
): Record<ReportPartName, boolean> {
  return { device: true, logs: true, errors: true, playback: !discreet, screenshot: !discreet };
}

const UNKNOWN = 'unknown';

function browserOf(userAgent: string): { browser: string; browserVersion: string } {
  const patterns: [string, RegExp][] = [
    ['Edge', /Edg\/([\d.]+)/],
    ['Firefox', /Firefox\/([\d.]+)/],
    ['Quest Browser', /OculusBrowser\/([\d.]+)/],
    ['Chrome', /Chrome\/([\d.]+)/],
    ['Safari', /Version\/([\d.]+).*Safari/],
  ];
  for (const [browser, pattern] of patterns) {
    const version = userAgent.match(pattern)?.[1];
    if (version) return { browser, browserVersion: version };
  }
  return { browser: UNKNOWN, browserVersion: UNKNOWN };
}

function osOf(userAgent: string): string {
  if (/iPhone|iPad|iPod/.test(userAgent)) return 'iOS';
  if (/Android/.test(userAgent)) return 'Android';
  if (/Mac OS X|Macintosh/.test(userAgent)) return 'macOS';
  if (/Windows/.test(userAgent)) return 'Windows';
  if (/CrOS/.test(userAgent)) return 'ChromeOS';
  if (/Linux/.test(userAgent)) return 'Linux';
  return UNKNOWN;
}

function canPlay(video: HTMLVideoElement | null, type: string): string {
  if (!video) return 'not_collected';
  try {
    return video.canPlayType(type) || 'no';
  } catch {
    return 'not_collected';
  }
}

/** The locale as language, script and region only (never extensions or private use). */
function localeOf(language: string): string | undefined {
  try {
    const locale = new Intl.Locale(language);
    return [locale.language, locale.script, locale.region].filter(Boolean).join('-');
  } catch {
    return undefined;
  }
}

/**
 * Device and app: enums, bounded numbers and numeric versions, with honest "unknown" and
 * "not_collected" where the browser does not say. Never the user agent string.
 */
export function collectDeviceInfo(appVersion: string): Record<string, unknown> {
  const userAgent = typeof navigator === 'undefined' ? '' : navigator.userAgent;
  const video = typeof document === 'undefined' ? null : document.createElement('video');
  const mediaSource =
    typeof window !== 'undefined' && ('ManagedMediaSource' in window || 'MediaSource' in window);
  return {
    platform: 'web',
    os: osOf(userAgent),
    ...browserOf(userAgent),
    appVersion: appVersion || UNKNOWN,
    deviceClass: 'web',
    // Web declares its view per playback request, not one class for the device.
    presentationClass: 'not_collected',
    capabilities: {
      mediaSource,
      nativeHls: canPlay(video, 'application/vnd.apple.mpegurl'),
      h264: canPlay(video, 'video/mp4; codecs="avc1.640028"'),
      hevc: canPlay(video, 'video/mp4; codecs="hvc1.1.6.L120.90"'),
      av1: canPlay(video, 'video/mp4; codecs="av01.0.08M.08"'),
      vp9: canPlay(video, 'video/webm; codecs="vp9"'),
      webxr: typeof navigator !== 'undefined' && 'xr' in navigator,
    },
    ...(typeof window === 'undefined'
      ? {}
      : {
          screen: {
            width: window.screen?.width ?? 0,
            height: window.screen?.height ?? 0,
            pixelRatio: window.devicePixelRatio || 1,
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
          },
        }),
    ...(typeof navigator !== 'undefined' && navigator.language
      ? { locale: localeOf(navigator.language) }
      : {}),
    discreetMode: readDiscreetMode(),
  };
}

/** Each text part, as the exact JSON text Send would send (cleaned as Core cleans it). */
export function buildTextParts(appVersion: string): Record<TextPartName, string> {
  const hosts = ownServerHosts();
  const encode = (part: TextPartName, value: unknown) => {
    try {
      return JSON.stringify(sanitizePart(part, value, hosts).value, null, 2);
    } catch (error) {
      // A part the schema cannot hold at all is sent empty rather than refused whole.
      if (error instanceof InvalidPartError) return '{}';
      throw error;
    }
  };
  return {
    device: encode('device', collectDeviceInfo(appVersion)),
    logs: encode('logs', snapshotLogs()),
    errors: encode('errors', snapshotErrors()),
    playback: encode('playback', snapshotPlayback()),
  };
}

/** The description as Send would send it. */
export function redactDescription(text: string): string {
  return redactText(text.trim(), ownServerHosts()).text;
}
