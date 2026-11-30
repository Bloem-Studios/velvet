import { createHash } from 'node:crypto';

// Bloem: what the Silo façade's sessions (sessions.js) and history (history.js) share when they
// turn a Velvet play-log row (Core's camelCase JSON) into Silo's wire shape (bloem-server
// internal/apiv2 wire.go): the person, the delivery decisions, the time format, units, the signed
// poster, the capability revision and the list query parameters.

export const LIST_LIMIT_DEFAULT = 50;
export const LIST_LIMIT_MAX = 200;

// Velvet's intent is Silo's play method; Silo derives the per-stream decisions the same way
// (handlers.sessionComponentDecision). A Velvet transcode re-encodes video and audio.
const DECISIONS = Object.freeze({
  direct: Object.freeze({ video: 'direct', audio: 'direct' }),
  remux: Object.freeze({ video: 'remux', audio: 'remux' }),
  transcode: Object.freeze({ video: 'transcode', audio: 'transcode' }),
});

/** A trimmed string, '' for anything else. */
export const text = (value) => (typeof value === 'string' ? value.trim() : '');

/** A positive finite number, 0 for anything else. */
export const positive = (value) =>
  typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;

/** Silo's resolution class for a source height (playback.resolutionLabelV3). */
export const resolutionLabel = (height) =>
  height >= 2160 ? '2160p' : height >= 1080 ? '1080p' : height >= 720 ? '720p' : '480p';

/** Bits per second to whole kbps; null when unknown. */
export const kbps = (bitsPerSecond) => {
  const value = Math.round(positive(bitsPerSecond) / 1000);
  return value > 0 ? value : null;
};

/**
 * An RFC 3339 time as Silo writes it (UTC, exactly three fractional digits, Z), or null when it is
 * missing, unreadable or Go's zero time. Extra fractional digits are cut, not rounded, as Silo's
 * Instant truncates.
 */
export function siloInstant(value) {
  if (typeof value !== 'string') return null;
  const match = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/i.exec(
    value.trim()
  );
  if (!match) return null;
  const millis = (match[2] ?? '').slice(0, 3).padEnd(3, '0');
  const ms = Date.parse(`${match[1]}.${millis}${match[3].toUpperCase()}`);
  return Number.isFinite(ms) && ms > 0 ? new Date(ms).toISOString() : null;
}

/**
 * The viewer: Velvet's account digest is both Silo's user and profile id ('unknown' when Core
 * gave none); the name is the display name, else the email, else "Unknown".
 */
export function personOf(row) {
  const accountDigest = text(row.accountDigest) || 'unknown';
  const name = text(row.displayName) || text(row.email);
  return { accountDigest, name, username: name || 'Unknown' };
}

/**
 * How Velvet delivered it: `{playMethod, decisions}`, where playMethod is the intent when it is
 * direct, remux or transcode ('' otherwise) and decisions `{video, audio}` or null when unknown.
 */
export function deliveryOf(row) {
  const intent = text(row.intent);
  return Object.hasOwn(DECISIONS, intent)
    ? { playMethod: intent, decisions: DECISIONS[intent] }
    : { playMethod: '', decisions: null };
}

/** The signed poster path for the row's scene, or null (no scene or library, or signing failed). */
export function posterOf(row, posterUrl) {
  const sceneId = text(row.sceneId);
  const libraryId = text(row.libraryId);
  if (!sceneId || !libraryId || typeof posterUrl !== 'function') return null;
  try {
    const url = posterUrl({ sceneId, libraryId });
    return typeof url === 'string' && url ? url : null;
  } catch {
    return null;
  }
}

/** A frozen capability document with Silo's `revision`: 16 hex of the body's SHA-256. */
export function capabilityDocument(body) {
  const revision = createHash('sha256').update(JSON.stringify(body)).digest('hex').slice(0, 16);
  return Object.freeze({ revision, ...body });
}

/** A query parameter given once, '' when absent; null when repeated or not a plain value. */
export const queryValue = (req, name) => {
  const value = req.query?.[name];
  if (value === undefined) return '';
  return typeof value === 'string' ? value : null;
};

/** Silo's `limit`: the default when empty, an integer 1–200, else null. */
export const parseLimit = (raw) => {
  if (raw === '') return LIST_LIMIT_DEFAULT;
  if (typeof raw !== 'string' || !/^\d{1,4}$/.test(raw)) return null;
  const limit = Number(raw);
  return limit >= 1 && limit <= LIST_LIMIT_MAX ? limit : null;
};
