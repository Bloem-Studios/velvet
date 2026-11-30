import { t } from '@lingui/core/macro';

import { getFormattingLocale } from '../../i18n/formattingLocale';
import { formatRuntime } from '../movies/formatRuntime';

/** Display name, else email, else "Unknown" with the start of the account digest. */
export const personLabel = (person: {
  displayName: string;
  email: string;
  accountDigest: string;
}): string => {
  if (person.displayName.trim()) return person.displayName.trim();
  if (person.email.trim()) return person.email.trim();
  const prefix = person.accountDigest.slice(0, 8);
  return t`Unknown (${prefix})`;
};

export const intentLabel = (intent: string): string => {
  switch (intent) {
    case 'direct':
      return t`Direct`;
    case 'remux':
      return t`Remux`;
    case 'transcode':
      return t`Transcode`;
    default:
      return intent || t`Unknown`;
  }
};

// Core's transcode backends (internal/playback: playbackHardwareBackendSupported, plus software).
const executorNames: Record<string, string> = {
  qsv: 'QSV',
  vaapi: 'VA-API',
  nvidia: 'NVENC',
  amf: 'AMF',
  videotoolbox: 'VideoToolbox',
  v4l2m2m: 'V4L2',
};

const executorLabel = (executor: string): string =>
  executor === 'software' ? t`Software` : (executorNames[executor] ?? executor.toUpperCase());

/** "Direct", "Remux", or "Transcode · QSV" (the encoder that does the work). */
export const deliveryLabel = (session: { intent: string; executor: string }): string => {
  const label = intentLabel(session.intent);
  return session.intent === 'transcode' && session.executor
    ? `${label} · ${executorLabel(session.executor)}`
    : label;
};

/** "1080p" from the delivered height; empty when unknown. */
export const resolutionLabel = (height: number): string => (height > 0 ? `${height}p` : '');

/** Bits per second as "8.4 Mbps"; empty when unknown. */
export const bitrateLabel = (bitrate: number): string => {
  if (!(bitrate > 0)) return '';
  const mbps = (bitrate / 1_000_000).toLocaleString(getFormattingLocale(), {
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  });
  return t`${mbps} Mbps`;
};

/** A local date and time, e.g. "29 Nov 2026, 21:30". */
export const formatWhen = (value: string | null | undefined): string => {
  if (!value) return '';
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? value
    : date.toLocaleString(getFormattingLocale(), { dateStyle: 'medium', timeStyle: 'short' });
};

/** "started just now", "started 12 min ago", "started 1h 05m ago". */
export const startedAgoLabel = (startedAt: string, now: number): string => {
  const elapsed = now - new Date(startedAt).getTime();
  if (!Number.isFinite(elapsed)) return '';
  const minutes = Math.floor(elapsed / 60_000);
  if (minutes < 1) return t`started just now`;
  if (minutes < 60) return t`started ${minutes} min ago`;
  const runtime = formatRuntime(elapsed);
  return t`started ${runtime} ago`;
};

/** How far along, 0-100, from a position and a duration; null when the duration is unknown. */
export const percentOf = (position: number, duration: number): number | null =>
  duration > 0 ? Math.min(100, Math.max(0, Math.round((position / duration) * 100))) : null;
