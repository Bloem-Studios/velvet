/**
 * Saved clips: a scene, a range and a name, saved from the player's A-B loop and
 * played back as that loop. This module holds the client's rules for a clip's range and name and
 * for the scene route's loop search; the clip itself lives in the user-data plugin.
 */

/** A clip name's bound, in UTF-8 bytes, as Core and the user-data plugin count it. */
export const MAXIMUM_CLIP_NAME_BYTES = 200;
/** Where a clip may end at the latest: 1,000,000 seconds, in milliseconds. */
export const MAXIMUM_CLIP_POSITION_MS = 1_000_000_000;

/** A range in seconds, as the player's A-B loop holds it. */
export interface LoopRange {
  startSeconds: number;
  endSeconds: number;
}

/**
 * A loop the page asks the player for (a saved clip): it replaces the A-B loop when the player
 * mounts and whenever key changes. Seeking to it is the page's.
 */
export interface LoopRequest extends LoopRange {
  key: string;
}

/** A range in whole milliseconds, as a clip stores it. */
export interface ClipRange {
  startMs: number;
  endMs: number;
}

const encoder = new TextEncoder();
const byteLength = (value: string): number => encoder.encode(value).length;

/** Whether a name, as the person typed it, is one a clip can be saved under. */
export const isValidClipName = (name: string): boolean => {
  const trimmed = name.trim();
  return trimmed.length > 0 && byteLength(trimmed) <= MAXIMUM_CLIP_NAME_BYTES;
};

/** 12:34, or 1:02:03 from an hour on. */
export const formatClipTime = (ms: number): string => {
  const total = Math.max(0, Math.floor(ms / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = String(total % 60).padStart(2, '0');
  return hours > 0
    ? `${hours}:${String(minutes).padStart(2, '0')}:${seconds}`
    : `${minutes}:${seconds}`;
};

/** The range as people read it: 12:34–13:10. */
export const formatClipRange = ({ startMs, endMs }: ClipRange): string =>
  `${formatClipTime(startMs)}–${formatClipTime(endMs)}`;

/**
 * The name a new clip starts with: the scene title and the range, "Beach day 12:34–13:10". The
 * range always survives; a title too long for the bound is shortened, by whole characters, and
 * ends with an ellipsis.
 */
export const defaultClipName = (sceneTitle: string, range: ClipRange): string => {
  const suffix = formatClipRange(range);
  const title = sceneTitle.trim();
  if (!title) return suffix;
  const full = `${title} ${suffix}`;
  if (byteLength(full) <= MAXIMUM_CLIP_NAME_BYTES) return full;
  const room = MAXIMUM_CLIP_NAME_BYTES - byteLength(` ${suffix}`) - byteLength('…');
  let kept = '';
  for (const character of title) {
    if (byteLength(kept + character) > room) break;
    kept += character;
  }
  return `${kept.trimEnd()}… ${suffix}`;
};

/**
 * The A-B loop's range as a clip stores it: whole milliseconds, never before 0, ending after it
 * starts and within the bound. Undefined when the loop is not a range a clip can hold.
 */
export const clipRangeFromLoop = ({
  startSeconds,
  endSeconds,
}: LoopRange): ClipRange | undefined => {
  if (!Number.isFinite(startSeconds) || !Number.isFinite(endSeconds) || endSeconds <= startSeconds)
    return undefined;
  const startMs = Math.max(0, Math.round(startSeconds * 1000));
  const endMs = Math.min(
    MAXIMUM_CLIP_POSITION_MS,
    Math.max(startMs + 1, Math.round(endSeconds * 1000))
  );
  return endMs > startMs ? { startMs, endMs } : undefined;
};

/** A clip's range as the player's A-B loop holds it. */
export const loopFromClip = ({ startMs, endMs }: ClipRange): LoopRange => ({
  startSeconds: startMs / 1000,
  endSeconds: endMs / 1000,
});

/**
 * The scene route's search while it plays a clip: only the range, in milliseconds. The clip's
 * name never goes into the URL, so it never reaches browser history (discreet mode keeps scene
 * and clip names out of the tab and history).
 */
export interface SceneRouteSearch {
  loopStart?: number;
  loopEnd?: number;
}

const wholeMs = (value: unknown): number | undefined => {
  const parsed = typeof value === 'string' && value.trim() !== '' ? Number(value) : value;
  return typeof parsed === 'number' && Number.isSafeInteger(parsed) ? parsed : undefined;
};

/** Keeps a loop search only when it is a whole range a clip could hold; anything else is dropped. */
export const validateSceneRouteSearch = (search: Record<string, unknown>): SceneRouteSearch => {
  const loopStart = wholeMs(search.loopStart);
  const loopEnd = wholeMs(search.loopEnd);
  if (
    loopStart === undefined ||
    loopEnd === undefined ||
    loopStart < 0 ||
    loopEnd <= loopStart ||
    loopEnd > MAXIMUM_CLIP_POSITION_MS
  )
    return {};
  return { loopStart, loopEnd };
};

/** The scene route search that plays a clip. */
export const clipRouteSearch = ({ startMs, endMs }: ClipRange): Required<SceneRouteSearch> => ({
  loopStart: startMs,
  loopEnd: endMs,
});

/** The clip range a scene route search asks to play, if any. */
export const clipRangeFromSearch = (search: SceneRouteSearch): ClipRange | undefined =>
  search.loopStart !== undefined && search.loopEnd !== undefined
    ? { startMs: search.loopStart, endMs: search.loopEnd }
    : undefined;
