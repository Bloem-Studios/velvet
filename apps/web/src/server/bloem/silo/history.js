import { sendError } from './authRoutes.js';
import { CoreUnavailableError } from './core.js';
import {
  capabilityDocument,
  deliveryOf,
  kbps,
  parseLimit,
  personOf,
  positive,
  queryValue,
  resolutionLabel,
  siloInstant,
  text,
} from './wire.js';

// Bloem: Silo's admin playback history (bloem-server internal/apiv2 admin_playback_history.go)
// over Velvet Core's Play History (GET /api/v1/bloem/admin/activity/history, one row per viewing).
//
// A Velvet HistoryEntry becomes an AdminPlaybackHistoryEntry with every property Silo's OpenAPI
// requires. The apps need, with the right JSON type: session_id, user_id, username, media_title,
// media_type, completed, started_at (Android PlaybackHistoryEntry.kt, no null coercion, so its
// non-null String fields with defaults, such as series_title, must never be null); iOS
// PlaybackHistoryEntry.swift decodes the dates with fractional seconds. What Velvet does not
// know is null, Silo's empty string, or false.
//
// Paging is Core's: Core's nextCursor is the app's next_cursor and comes back unchanged. The
// filters the apps send (user_id, profile_id, completed) map to Core's; Silo's others are ignored.

const LIST_PATH = '/api/v2/admin/playback-history';
const FILTER_ID_MAX = 1024;
const CURSOR_MAX = 8192;
const CORE_INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/;

/**
 * True when `cursor` has the shape of Core's History cursor: unpadded base64url of
 * "<RFC 3339 time>|<viewing id>" (activity.encodeCursor). Core still decides whether it is one of
 * its own.
 */
function isCoreCursor(cursor) {
  if (cursor.length > CURSOR_MAX || !/^[A-Za-z0-9_-]+$/.test(cursor)) return false;
  const decoded = Buffer.from(cursor, 'base64url');
  if (decoded.toString('base64url') !== cursor) return false;
  const textValue = decoded.toString('utf8');
  const bar = textValue.indexOf('|');
  if (bar < 0) return false;
  const stamp = textValue.slice(0, bar);
  return (
    textValue.slice(bar + 1) !== '' &&
    CORE_INSTANT.test(stamp) &&
    Number.isFinite(Date.parse(stamp))
  );
}

/**
 * One Velvet viewing (Core's camelCase HistoryEntry) as a Silo AdminPlaybackHistoryEntry. `now`
 * (ms) stands in for a start time Core did not give.
 */
export function toSiloHistoryEntry(viewing, { now = Date.now() } = {}) {
  const row = viewing && typeof viewing === 'object' ? viewing : {};
  const sceneId = text(row.sceneId);
  const libraryId = text(row.libraryId);
  const libraryName = text(row.libraryName);
  const { accountDigest, name, username } = personOf(row);
  const { playMethod, decisions } = deliveryOf(row);
  const durationSeconds = positive(row.durationMs) / 1000;
  const height = Math.trunc(positive(row.height));
  const clientIp = text(row.clientIp);
  const lastActivity = siloInstant(row.lastActivityAt);
  const startedAt = siloInstant(row.startedAt) ?? lastActivity ?? new Date(now).toISOString();
  const ended = siloInstant(row.endedAt);
  const endedAt = ended ?? lastActivity ?? startedAt;

  return {
    session_id: text(row.id),
    user_id: accountDigest,
    username,
    profile_id: accountDigest,
    // Silo: the profile's name at the time, or the profile id when none was recorded.
    profile_name: name || accountDigest,
    media_item_id: sceneId,
    // Velvet has no media file ids; the scene is the closest identity Silo's required id can carry.
    media_file_id: sceneId || 'unknown',
    media_title: text(row.sceneTitle),
    media_type: 'movie',
    play_method: playMethod,
    started_at: startedAt,
    ended_at: endedAt,
    end_position_seconds: positive(row.furthestPositionMs) / 1000,
    duration_seconds: durationSeconds > 0 ? durationSeconds : null,
    completed: row.completed === true,
    // Velvet measures watch time on every viewing; it records no pauses or start position.
    played_seconds: positive(row.watchedMs) / 1000,
    series_title: '',
    season_number: null,
    episode_number: null,
    measured: true,
    start_position_seconds: null,
    paused_seconds: 0,
    measured_since: startedAt,
    measured_until: lastActivity ?? endedAt,
    client_ip: clientIp || null,
    device_id: null,
    device_platform: 'web',
    client_name: 'Velvet Web',
    client_version: null,
    video_decision: decisions?.video ?? null,
    audio_decision: decisions?.audio ?? null,
    // A viewing Core closed was stopped; one it has not closed yet has no known end.
    end_reason: ended ? 'stopped' : null,
    subtitle: null,
    lifecycle_seq: null,
    route_facts_recorded: false,
    target_video_codec: null,
    target_resolution: null,
    target_audio_codec: null,
    target_audio_channels: null,
    output_container: null,
    output_protocol: null,
    target_bitrate_kbps: null,
    transcode_hw_accel: null,
    tone_map_mode: null,
    adaptation_reasons: [],
    reporting_node: 'velvet',
    stream_location: 'remote',
    compat_origin: false,
    is_jellyfin_client: false,
    routing_execution: null,
    routing_execution_node_id: null,
    routing_execution_node_name: null,
    routing_egress: null,
    routing_egress_node_id: null,
    routing_egress_node_name: null,
    source_video_codec: null,
    source_resolution: height > 0 ? resolutionLabel(height) : null,
    source_audio_codec: null,
    source_audio_channels: null,
    source_container: null,
    // Core's bitrate is the source rendition's, in bits per second.
    source_bitrate_kbps: kbps(row.bitrate),
    source_hdr: null,
    source_video_range_type: null,
    library_id: libraryId || null,
    library_name: libraryName || null,
  };
}

// Only what Velvet's rows carry: client_ip, the stream decisions and end_reason ("stopped").
const capabilities = capabilityDocument({
  state: 'available',
  allowed: true,
  available: true,
  ended_before: false,
  watch_measurement: false,
  client_ip: true,
  device_identity: false,
  client_identity: false,
  stream_decisions: true,
  end_reason: true,
  end_reason_values: ['stopped'],
  lifecycle_seq: false,
  route_facts: false,
  rich_filters: false,
  session_detail: false,
  series_filter: false,
});

/**
 * Core's History parameters from the app's query: `{limit, cursor, accountDigest, completed}`,
 * `{empty: true}` when the user and profile filters name different accounts, or null when the
 * query is invalid.
 */
function historyQuery(req) {
  const raw = Object.fromEntries(
    ['limit', 'cursor', 'user_id', 'profile_id', 'completed'].map((name) => [
      name,
      queryValue(req, name),
    ])
  );
  if (Object.values(raw).includes(null)) return null;

  const limit = parseLimit(raw.limit);
  if (limit === null) return null;
  if (raw.cursor !== '' && !isCoreCursor(raw.cursor)) return null;

  const userId = raw.user_id.trim();
  const profileId = raw.profile_id.trim();
  if (userId.length > FILTER_ID_MAX || profileId.length > FILTER_ID_MAX) return null;
  // Velvet's user and profile are one account: two different ones match nothing.
  if (userId && profileId && userId !== profileId) return { empty: true };

  let completed;
  if (raw.completed === 'true' || raw.completed === 'false') {
    completed = raw.completed === 'true';
  } else if (raw.completed !== '' && raw.completed !== 'all') {
    return null;
  }

  return {
    limit,
    ...(raw.cursor ? { cursor: raw.cursor } : {}),
    ...(userId || profileId ? { accountDigest: userId || profileId } : {}),
    ...(completed === undefined ? {} : { completed }),
  };
}

/**
 * Registers the playback history routes on the façade router, before its /api/v2 catch-all.
 * Core failures go to the router's error handler (503); a cursor Core refuses is the app's 400.
 */
export function registerHistoryRoutes(router, { core, requireSiloAdmin, rateLimiter, now }) {
  const admin = [rateLimiter, requireSiloAdmin];
  const noStore = (res) => res.set('Cache-Control', 'no-store');

  router.get(`${LIST_PATH}/capabilities`, ...admin, (req, res) => {
    noStore(res);
    res.json(capabilities);
  });

  router.get(LIST_PATH, ...admin, async (req, res, next) => {
    const query = historyQuery(req);
    if (!query) return sendError(res, 400, 'invalid_request');
    noStore(res);
    if (query.empty) return res.json({ items: [], page: { has_more: false } });

    let page;
    try {
      page = await core.listHistory(query);
    } catch (error) {
      // Every parameter was checked here, so Core's 400 means it did not issue the cursor.
      if (error instanceof CoreUnavailableError && error.status === 400) {
        return sendError(res, 400, 'invalid_request');
      }
      return next(error);
    }
    const at = now();
    return res.json({
      items: page.items.map((item) => toSiloHistoryEntry(item, { now: at })),
      page: page.nextCursor
        ? { has_more: true, next_cursor: page.nextCursor }
        : { has_more: false },
    });
  });
}
