import express from 'express';

import { sendError } from './authRoutes.js';
import {
  capabilityDocument,
  deliveryOf,
  kbps,
  parseLimit,
  personOf,
  posterOf,
  positive,
  queryValue,
  resolutionLabel,
  siloInstant,
  text,
} from './wire.js';

// Bloem: Silo's admin sessions surface (bloem-server internal/apiv2 admin_sessions.go,
// admin_playback_commands.go, admin_playback_terminate.go) over Velvet Core's play log.
//
// A Velvet LiveSession becomes an AdminPlaybackSession. Both Bloem Admin apps decode the rows
// strictly enough that every row must carry, with the right JSON type: session_id, user_id,
// username, profile_id, media_title, media_type, play_method, position_seconds, file_duration
// (null allowed), is_paused, a non-null boolean transcode_audio and integer (or null) *_kbps
// fields (Android AdminSession.kt, Json { ignoreUnknownKeys } without null coercion). Silo's
// other always-present fields are filled too; what Velvet does not know is null or left out as
// Silo's OpenAPI allows.
//
// Velvet knows no pause state (is_paused is always false) and cannot pause, resume or message a
// player: those answer 501. Stop and terminate both end the session through Core.

const SESSION_ID_MAX = 128;
const CURSOR_PREFIX = 's1:';
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const MAX_SEQUENCE = Number.MAX_SAFE_INTEGER;

/**
 * One Velvet LiveSession (Core's camelCase JSON) as a Silo AdminPlaybackSession.
 * `posterUrl({sceneId, libraryId})` gives the signed poster path (or nothing); `now` (ms) stands in
 * for a start time Core did not give.
 */
export function toSiloSession(live, { posterUrl, now = Date.now() } = {}) {
  const session = live && typeof live === 'object' ? live : {};
  const sceneId = text(session.sceneId);
  const libraryId = text(session.libraryId);
  const libraryName = text(session.libraryName);
  const { accountDigest, username } = personOf(session);
  const { playMethod, decisions } = deliveryOf(session);
  const durationSeconds = Math.round(positive(session.durationMs) / 1000);
  const height = Math.trunc(positive(session.height));
  const sourceKbps = kbps(session.bitrate);
  const clientIp = text(session.clientIp);
  const deviceLabel = text(session.deviceLabel);
  const startedAt = siloInstant(session.startedAt) ?? new Date(now).toISOString();
  const updatedAt = siloInstant(session.lastActivityAt) ?? startedAt;
  const poster = posterOf(session, posterUrl);

  return {
    session_id: text(session.sessionId),
    user_id: accountDigest,
    username,
    profile_id: accountDigest,
    // Velvet has no media file ids; the scene is the closest identity Silo's required ids can carry.
    media_file_id: sceneId || 'unknown',
    requested_media_file_id: sceneId || 'unknown',
    ...(sceneId ? { media_item_id: sceneId } : {}),
    media_title: text(session.sceneTitle),
    media_type: 'movie',
    ...(libraryId ? { library_id: libraryId } : {}),
    ...(libraryName ? { library_name: libraryName } : {}),
    ...(poster ? { poster_url: poster } : {}),
    play_method: playMethod,
    ...(decisions
      ? {
          effective_play_method: playMethod,
          video_decision: decisions.video,
          audio_decision: decisions.audio,
        }
      : {}),
    transcode_audio: playMethod === 'transcode',
    reporting_node: 'velvet',
    file_duration: durationSeconds > 0 ? durationSeconds : null,
    position_seconds: positive(session.positionMs) / 1000,
    is_paused: false,
    has_playback_control: false,
    started_at: startedAt,
    updated_at: updatedAt,
    ...(clientIp ? { client_ip: clientIp } : {}),
    ...(deviceLabel ? { client_label: deviceLabel } : {}),
    client_name: 'Velvet Web',
    device_platform: 'web',
    stream_location: 'remote',
    audio_track_index: 0,
    // Core's bitrate is the selected source rendition's: the stream for direct play and remux,
    // unknown for a transcode.
    source_bitrate_kbps: sourceKbps,
    stream_bitrate_kbps: decisions && playMethod !== 'transcode' ? sourceKbps : null,
    target_bitrate_kbps: null,
    source_audio_channels: null,
    ...(height > 0
      ? { source_video_height: height, source_video_resolution: resolutionLabel(height) }
      : {}),
    subtitle: null,
  };
}

const capabilities = capabilityDocument({
  state: 'available',
  allowed: true,
  available: true,
  user_filter: true,
  summary: false,
  node_observations: false,
  effective_play_method: true,
  effective_play_method_values: ['direct', 'remux', 'transcode'],
  is_jellyfin_client: false,
  transcode_hw_accel: false,
  tone_map_mode: false,
  tone_map_mode_values: [],
  client_build: false,
  client_channel: false,
  target_audio_channels: false,
  network_access_route: false,
  stream_location: true,
  node_routing: false,
  output_format: false,
  source_video_height: true,
  device_identity: true,
  lifecycle_events: false,
  adaptation_reasons: false,
  subtitle: false,
  egress: false,
  adaptation_reason_values: [],
});

const encodeCursor = (sessionId) =>
  Buffer.from(`${CURSOR_PREFIX}${sessionId}`, 'utf8').toString('base64url');

/** The session id a cursor of ours names, or null. */
const decodeCursor = (cursor) => {
  if (!/^[A-Za-z0-9_-]+$/.test(cursor)) return null;
  const decoded = Buffer.from(cursor, 'base64url').toString('utf8');
  if (
    !decoded.startsWith(CURSOR_PREFIX) ||
    encodeCursor(decoded.slice(CURSOR_PREFIX.length)) !== cursor
  ) {
    return null;
  }
  return decoded.slice(CURSOR_PREFIX.length);
};

/** `{limit, after, userId}` from the list query, or null when it is invalid. */
function listQuery(req) {
  const limitRaw = queryValue(req, 'limit');
  const cursor = queryValue(req, 'cursor');
  const userId = queryValue(req, 'user_id');
  if (limitRaw === null || cursor === null || userId === null) return null;
  const limit = parseLimit(limitRaw);
  if (limit === null) return null;
  let after = null;
  if (cursor !== '') {
    after = decodeCursor(cursor);
    if (after === null) return null;
  }
  return { limit, after, userId };
}

const validSessionId = (id) => typeof id === 'string' && id !== '' && id.length <= SESSION_ID_MAX;

/** Silo's command identity: a UUID command_id and a positive safe-integer sequence. */
const commandIdentity = (body) => {
  if (!body || typeof body !== 'object' || Array.isArray(body)) return null;
  const { command_id: commandId, sequence } = body;
  if (typeof commandId !== 'string' || !UUID.test(commandId)) return null;
  if (!Number.isSafeInteger(sequence) || sequence < 1 || sequence > MAX_SEQUENCE) return null;
  return { commandId, sequence };
};

/**
 * Registers the admin session routes on the façade router, before its /api/v2 catch-all.
 * `core` is the Core client (core.js); Core failures go to the router's error handler (503).
 */
export function registerSessionRoutes(
  router,
  { core, requireSiloAdmin, rateLimiter, posterUrl, now = Date.now }
) {
  const admin = [rateLimiter, requireSiloAdmin];
  const jsonBody = express.json({ limit: '16kb' });
  const noStore = (res) => res.set('Cache-Control', 'no-store');

  router.get('/api/v2/admin/sessions/capabilities', ...admin, (req, res) => {
    noStore(res);
    res.json(capabilities);
  });

  router.get('/api/v2/admin/sessions', ...admin, async (req, res, next) => {
    const query = listQuery(req);
    if (!query) return sendError(res, 400, 'invalid_request');
    let live;
    try {
      live = await core.listLive();
    } catch (error) {
      return next(error);
    }
    const at = now();
    const rows = live
      .map((item) => toSiloSession(item, { posterUrl, now: at }))
      .filter((row) => row.session_id !== '')
      .filter((row) => query.userId === '' || row.user_id === query.userId)
      .filter((row) => query.after === null || row.session_id > query.after)
      .sort((a, b) => (a.session_id < b.session_id ? -1 : a.session_id > b.session_id ? 1 : 0));
    const items = rows.slice(0, query.limit);
    const hasMore = rows.length > items.length;
    noStore(res);
    return res.json({
      items,
      page: hasMore
        ? { has_more: true, next_cursor: encodeCursor(items.at(-1).session_id) }
        : { has_more: false },
    });
  });

  // Stop: Silo's sequenced command receipt. Velvet applies it at once on the server; a session
  // Core no longer has is 404 (the apps already handle a stop on a vanished session).
  router.post(
    '/api/v2/admin/sessions/:sessionId/stop',
    ...admin,
    jsonBody,
    async (req, res, next) => {
      const { sessionId } = req.params;
      const identity = commandIdentity(req.body);
      if (!validSessionId(sessionId) || !identity) return sendError(res, 400, 'invalid_request');
      let outcome;
      try {
        outcome = await core.stopSession(sessionId);
      } catch (error) {
        return next(error);
      }
      noStore(res);
      if (outcome === 'not_found') return sendError(res, 404, 'session_not_found');
      return res.status(202).json({
        command_id: identity.commandId,
        sequence: identity.sequence,
        outcome: 'applied',
        delivery: 'server',
      });
    }
  );

  // Terminate: the same Core stop, as Silo's terminate receipt. Already gone converges (200,
  // already_revoked). The optional reason is not kept: Core's stop takes none.
  router.post(
    '/api/v2/admin/sessions/:sessionId/terminate',
    ...admin,
    jsonBody,
    async (req, res, next) => {
      const { sessionId } = req.params;
      if (!validSessionId(sessionId)) return sendError(res, 400, 'invalid_request');
      let outcome;
      try {
        outcome = await core.stopSession(sessionId);
      } catch (error) {
        return next(error);
      }
      noStore(res);
      return res.json({
        session_id: sessionId,
        authority_revoked: true,
        already_revoked: outcome === 'not_found',
        durable_state: 'stopped',
        client_notified: false,
        delivery: 'server',
      });
    }
  );

  // Velvet's player has no control lane: it cannot be paused, resumed or messaged.
  for (const action of ['pause', 'resume', 'message']) {
    router.post(`/api/v2/admin/sessions/:sessionId/${action}`, ...admin, (req, res) =>
      sendError(res, 501, 'not_supported')
    );
  }

  // No realtime channel: the apps fall back to polling.
  router.post('/api/v2/events/ws-ticket', ...admin, (req, res) =>
    sendError(res, 501, 'not_supported')
  );
}
