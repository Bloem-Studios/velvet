import crypto from 'node:crypto';

// Bloem: the Silo playback protocol v3 documents the façade answers (docs/bloem/silo-client-api-survey.md,
// "Playback"): the capability document, the control-socket capability (off), and the start/replan decision with
// its one plan shape, `original_http`: the client plays Velvet's original file from /api/v2/stream/{sid}
// (playback.js) with Range. Every member Apple's strict decoder requires is present with its JSON type
// (APIv2PlaybackModels.swift, PlaybackProtocolV3Models.swift); Android and Roku read subsets.

export const PROTOCOL_VERSION = 3;
export const FEATURE_PLAN = 'playback_plan_v3';
export const FEATURE_NEUTRAL = 'neutral_playback_v3_contract_v1';
export const FEATURE_HEADER_AUTH = 'header_authenticated_media_v1';
export const FEATURE_SEQUENCED = 'sequenced_progress_v1';

// The capability document's features: the four every app requires, plus the ones this façade honours (the plan
// always carries source.duration_seconds; an attempt never switches files).
export const CAPABILITY_FEATURES = Object.freeze([
  FEATURE_PLAN,
  FEATURE_NEUTRAL,
  FEATURE_HEADER_AUTH,
  FEATURE_SEQUENCED,
  'plan_source_duration_v1',
  'fixed_media_file_v1',
]);
// A decision's server_features: protocol-v3 plan features only (Silo: sequenced progress is negotiated on
// /playback/capabilities). Apple needs playback_plan_v3, Android also the neutral contract.
export const SERVER_FEATURES = Object.freeze([
  FEATURE_PLAN,
  FEATURE_NEUTRAL,
  FEATURE_HEADER_AUTH,
  'plan_source_duration_v1',
]);
export const DELIVERIES = Object.freeze(['original_http']);

const digest = (value) =>
  crypto.createHash('sha256').update(JSON.stringify(value)).digest('hex').slice(0, 32);

/** GET /api/v2/playback/capabilities: `{ body, etag }`. `revision` is a digest of the rest, as Silo's. */
export function capabilitiesDocument(installationId) {
  const rest = {
    installation_id: installationId,
    state: 'available',
    allowed: true,
    protocol_versions: [PROTOCOL_VERSION],
    features: [...CAPABILITY_FEATURES],
    deliveries: [...DELIVERIES],
  };
  const revision = digest(rest);
  return { body: { ...rest, revision }, etag: `"${revision}"` };
}

/** GET /api/v2/playback/sessions/control/capabilities: Velvet has no remote-control socket. */
export function controlCapabilitiesDocument() {
  const rest = { available: false, protocol: '', state: 'not_configured', allowed: false };
  return { ...rest, revision: digest(rest) };
}

// Core's container is ffprobe's format name ("mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm", "avi", "asf", ...).
// Silo names one container per plan; Roku maps only mp4 and mkv, Android's direct list is mp4/m4v/mov/webm/mkv/
// avi/ts/m2ts, Apple's player reads nearly anything.
const CONTAINERS = [
  [/(^|,)(mp4|mov|m4v|m4a|3gp)(,|$)/, 'mp4', 'video/mp4'],
  [/(^|,)matroska(,|$)/, 'mkv', 'video/x-matroska'],
  [/(^|,)webm(,|$)/, 'webm', 'video/webm'],
  [/(^|,)avi(,|$)/, 'avi', 'video/x-msvideo'],
  [/(^|,)asf(,|$)/, 'wmv', 'video/x-ms-wmv'],
  [/(^|,)mpegts(,|$)/, 'ts', 'video/mp2t'],
  [/(^|,)flv(,|$)/, 'flv', 'video/x-flv'],
  [/(^|,)mpeg(,|$)/, 'mpeg', 'video/mpeg'],
];

/** `{ container, mimeType }` for Core's container name; '' / null when unknown. */
export function siloContainer(coreContainer) {
  const name = typeof coreContainer === 'string' ? coreContainer.trim().toLowerCase() : '';
  for (const [pattern, container, mimeType] of CONTAINERS) {
    if (pattern.test(name)) return { container, mimeType };
  }
  return { container: name.split(',')[0] || '', mimeType: null };
}

const HDR = Object.freeze({
  hdr10: 'hdr10',
  'hdr10+': 'hdr10_plus',
  hlg: 'hlg',
  dolby_vision: 'dolby_vision',
  dv: 'dolby_vision',
});

/** Silo's dynamic range name for Core's hdrFormat ('' = SDR). */
export const dynamicRange = (hdrFormat) =>
  HDR[
    String(hdrFormat || '')
      .trim()
      .toLowerCase()
  ] || 'sdr';

const positiveInt = (value) => (Number.isSafeInteger(value) && value > 0 ? value : null);
const seconds = (ms) => (Number.isFinite(ms) && ms > 0 ? Math.round(ms) / 1000 : null);

/** Apple's subtitle_fidelity_policy for the request's preference (Silo's subtitlePolicyNameV3). */
export const subtitlePolicy = (preference) =>
  preference === 'preserve' || preference === 'require_authored_fidelity'
    ? 'require_authored_fidelity'
    : 'allow_simplified_rendering';

/** The stream URL: header-authenticated clients get the bare path (Apple refuses any query but `seek`). */
export const streamUrl = (sessionId, streamToken) =>
  `/api/v2/stream/${sessionId}${streamToken ? `?st=${encodeURIComponent(streamToken)}` : ''}`;

/**
 * The original_http plan for a façade session (playbackSessions.js record). `playerStartSeconds` is where the
 * player starts (the resume position on start, the requested position on a seek replan).
 */
export function buildPlan(session, { playerStartSeconds = 0, streamToken = '' } = {}) {
  const media = session.media ?? {};
  const durationSeconds = seconds(session.durationMs);
  const bitrateKbps = positiveInt(media.bitrate)
    ? Math.max(1, Math.round(media.bitrate / 1000))
    : null;
  const range = dynamicRange(media.hdrFormat);
  const start =
    Number.isFinite(playerStartSeconds) && playerStartSeconds > 0 ? playerStartSeconds : 0;
  const planAttemptKey = crypto
    .createHash('sha256')
    .update(`velvet-original-http\0${session.id}\0${session.fileId}`)
    .digest('hex')
    .slice(0, 40);
  return {
    protocol_version: PROTOCOL_VERSION,
    plan_id: `velvet-original-${session.id}`,
    plan_attempt_key: planAttemptKey,
    session_id: session.id,
    delivery: 'original_http',
    stream: {
      url: streamUrl(session.id, streamToken),
      protocol: 'http_progressive',
      ...(media.container ? { container: media.container } : {}),
      ...(media.mimeType ? { mime_type: media.mimeType } : {}),
      headers: {},
      header_refresh: 'none',
    },
    timeline: {
      source_start_seconds: 0,
      stream_origin_seconds: 0,
      player_start_seconds: durationSeconds ? Math.min(start, durationSeconds) : start,
      timeline_offset_seconds: 0,
      can_seek_anywhere: true,
      seek_restoration: 'player_position',
    },
    selected_tracks: {},
    effective_recipe: {
      ...(media.videoCodec ? { video_codec: media.videoCodec } : {}),
      ...(media.audioCodec ? { audio_codec: media.audioCodec } : {}),
      ...(positiveInt(media.width) ? { width: media.width } : {}),
      ...(positiveInt(media.height) ? { height: media.height } : {}),
      ...(bitrateKbps ? { bitrate_kbps: bitrateKbps } : {}),
      dynamic_range: range,
    },
    claims: {
      video: {
        hdr10: range === 'hdr10',
        hdr10_plus: false,
        hlg: range === 'hlg',
        dolby_vision: range === 'dolby_vision',
      },
      audio: { passthrough: false, atmos_preserved: false },
      subtitles: { ass_styling_preserved: false, bitmap_overlay: false, bitmap_sidecar: false },
    },
    subtitle: { mode: 'off', inventory: [] },
    transformations: [],
    applied_quirks: [],
    runtime_corrections: [],
    degradation_warnings: [],
    available_qualities: [],
    decision_reason: 'validated_original_playback',
    requested_media_file_id: session.fileId,
    effective_media_file_id: session.fileId,
    subtitle_fidelity_policy: session.subtitlePolicy || 'allow_simplified_rendering',
    source: {
      media_file_id: session.fileId,
      ...(durationSeconds ? { duration_seconds: durationSeconds } : {}),
      ...(media.container ? { container: media.container } : {}),
      ...(media.videoCodec ? { video_codec: media.videoCodec } : {}),
      ...(media.audioCodec ? { audio_codec: media.audioCodec } : {}),
      ...(positiveInt(media.width) ? { width: media.width } : {}),
      ...(positiveInt(media.height) ? { height: media.height } : {}),
      ...(bitrateKbps ? { bitrate_kbps: bitrateKbps } : {}),
      dynamic_range: range,
      hdr10_plus: false,
      dv_enhancement_layer: '',
    },
  };
}

/** The 201/200 decision around a playable plan. */
export const playableDecision = (sessionId, plan) => ({
  protocol_version: PROTOCOL_VERSION,
  server_features: [...SERVER_FEATURES],
  outcome: 'playable',
  session_id: sessionId,
  playback_plan: plan,
});

/** A terminal decision (no plan): `adaptation_unavailable` with Silo's terminal reason. */
export const terminalDecision = (sessionId, reason, message, retryable) => ({
  protocol_version: PROTOCOL_VERSION,
  server_features: [...SERVER_FEATURES],
  outcome: 'adaptation_unavailable',
  ...(sessionId ? { session_id: sessionId } : {}),
  terminal: { reason, message, retryable },
});
