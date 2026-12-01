// Bloem: Silo's apps need some ids as canonical decimal strings of positive integers (file ids and library ids
// ≤ int32, person ids int64; docs/bloem/silo-client-api-survey.md, gotcha 3), where Velvet uses UUIDs. This map
// hands out 1, 2, 3, ... per kind from a Valkey counter and keeps both directions, without expiry, so an id
// never changes. Content ids stay readable strings (contentIds below).

const KINDS = new Set(['file', 'person', 'library']);
const DECIMAL = /^[1-9][0-9]{0,9}$/;
const INT32_MAX = 2_147_483_647;
// The gateway's set() keeps a key without expiry at ttl 0; setIfAbsent() always sets one (≥ 1 s), so the claim
// gets ten years and is rewritten without expiry right after.
const NO_EXPIRY = 0;
const CLAIM_TTL_SECONDS = 10 * 365 * 24 * 3600;

/**
 * `createIdMap({ store })` with the gateway's Valkey client (`get`, `set(key, value, ttl)`, `setIfAbsent`,
 * `incr`). `toDecimal(kind, uuid)` → '123'; `fromDecimal(kind, '123')` → uuid or null.
 */
export function createIdMap({ store, prefix = 'bloem:silo:id:' }) {
  const forward = (kind, uuid) => `${prefix}${kind}:u:${uuid}`;
  const backward = (kind, number) => `${prefix}${kind}:n:${number}`;

  async function toDecimal(kind, uuid) {
    if (!KINDS.has(kind) || typeof uuid !== 'string' || !uuid) throw new TypeError('bad id map request');
    const known = await store.get(forward(kind, uuid));
    if (known) return String(known);
    const number = Number(await store.incr(`${prefix}${kind}:counter`));
    if (!Number.isSafeInteger(number) || number < 1 || number > INT32_MAX) throw new RangeError('id space used up');
    const claimed = await store.setIfAbsent(forward(kind, uuid), String(number), CLAIM_TTL_SECONDS);
    if (!claimed) {
      // Another request mapped the same uuid first: use its number (this one is skipped, never reused).
      return String(await store.get(forward(kind, uuid)));
    }
    await store.set(backward(kind, number), uuid, NO_EXPIRY);
    await store.set(forward(kind, uuid), String(number), NO_EXPIRY);
    return String(number);
  }

  async function fromDecimal(kind, value) {
    if (!KINDS.has(kind) || typeof value !== 'string' || !DECIMAL.test(value)) return null;
    const uuid = await store.get(backward(kind, Number(value)));
    return typeof uuid === 'string' && uuid ? uuid : null;
  }

  return { toDecimal, fromDecimal };
}

const UUID = '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}';
const PATTERNS = Object.freeze({
  movie: new RegExp(`^movie-(${UUID})$`, 'i'),
  series: new RegExp(`^series-(${UUID})$`, 'i'),
  season: new RegExp(`^season-(${UUID})-(\\d{1,4})$`, 'i'),
  episode: new RegExp(`^episode-(${UUID})$`, 'i'),
});

/**
 * Silo content ids for Velvet objects (design: movie libraries' scenes are movies; in scene libraries a studio is
 * a series, its scenes of one release year a season (year 0 = unknown), and a scene an episode).
 */
export const contentIds = Object.freeze({
  movie: (sceneId) => `movie-${sceneId}`,
  series: (studioId) => `series-${studioId}`,
  season: (studioId, year) => `season-${studioId}-${year}`,
  episode: (sceneId) => `episode-${sceneId}`,
  /** `{ type, sceneId?, studioId?, year? }` for a content id, or null. */
  parse(value) {
    if (typeof value !== 'string') return null;
    let match = PATTERNS.movie.exec(value);
    if (match) return { type: 'movie', sceneId: match[1].toLowerCase() };
    match = PATTERNS.episode.exec(value);
    if (match) return { type: 'episode', sceneId: match[1].toLowerCase() };
    match = PATTERNS.series.exec(value);
    if (match) return { type: 'series', studioId: match[1].toLowerCase() };
    match = PATTERNS.season.exec(value);
    if (match) return { type: 'season', studioId: match[1].toLowerCase(), year: Number(match[2]) };
    return null;
  },
});
