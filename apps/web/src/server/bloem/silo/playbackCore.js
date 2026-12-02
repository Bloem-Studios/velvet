import crypto from 'node:crypto';

import { CoreUnavailableError } from './core.js';
import { CoreRequestError } from './userCore.js';

// Bloem: what the Silo playback routes (playback.js) ask Velvet Core, always as the app's signed-in user
// (userCore.js), so Core's client policy, Now Playing, resume and history are that user's
// (docs/bloem/silo-client-velvet-notes.md):
// - the scene and its rendition (GET /api/v1/scenes/{id});
// - the original media's policy check (HEAD /api/v1/scenes/{id}/renditions/{rid}/media);
// - a playback plan (POST /api/v1/scenes/{id}/playback-plans), only for the Core playback session behind Velvet's
//   Now Playing and play log; the app plays the original file, never Core's HLS;
// - the playback session's activity (POST /api/v1/playback-sessions/{id}/activity) and its revocation (DELETE);
// - resume (GET/PUT/DELETE /api/v1/libraries/{lib}/scenes/{id}/resume) and history (PUT /api/v1/history/{id}),
//   with the account's clear generations (GET /api/v1/user-data).
// Writes are best effort: a failure is logged by operation and status by the caller and never fails playback.

export const WRITE_TIMEOUT_MS = 5_000;
// A scene counts as watched once 90% of it was played (Velvet's web player: isPlaybackCompleted).
export const WATCHED_FRACTION = 0.9;

// A capable native player, so Core plans the original file (intent direct) and starts no transcode: the app
// plays the original whatever Core would have chosen. Containers are ffprobe's names (Core matches any alias).
export const NATIVE_PLAYER_CAPABILITIES = Object.freeze({
  containers: [
    'mp4',
    'mov',
    'm4v',
    'matroska',
    'mkv',
    'webm',
    'avi',
    'asf',
    'mpegts',
    'flv',
    'mpeg',
  ],
  videoCodecs: [
    'h264',
    'hevc',
    'h265',
    'vp8',
    'vp9',
    'av1',
    'mpeg4',
    'mpeg2video',
    'msmpeg4v3',
    'wmv3',
    'vc1',
  ],
  audioCodecs: [
    'aac',
    'mp3',
    'ac3',
    'eac3',
    'opus',
    'vorbis',
    'flac',
    'alac',
    'wmav2',
    'pcm_s16le',
    'truehd',
    'dts',
  ],
  subtitleFormats: [
    'subrip',
    'srt',
    'ass',
    'ssa',
    'webvtt',
    'vtt',
    'mov_text',
    'hdmv_pgs_subtitle',
    'dvd_subtitle',
  ],
  hdrFormats: ['sdr', 'hdr10', 'hlg', 'dolby_vision'],
  maxWidth: 0,
  maxHeight: 0,
  maxBitrate: 0,
  projections: ['rectilinear', 'equirectangular', 'fisheye'],
  stereoLayouts: ['mono', 'side_by_side', 'top_bottom'],
  vrViewModes: ['viewport_2d', 'derived_2d'],
  preferredSourceIds: [],
  allowRemux: false,
  allowTranscode: false,
});

// The HLS route (a client that cannot play the original file): Core remuxes or transcodes into its HLS package,
// never plays the original directly (no source container is named 'hls'). Codecs come from the client's `hls`
// delivery capability (Silo names: h264, hevc, av1, vp9; aac, ac3, eac3, mp3, opus, flac), else H.264/AAC.
const HLS_VIDEO = new Set(['h264', 'hevc', 'av1', 'vp9']);
const HLS_AUDIO = new Set(['aac', 'ac3', 'eac3', 'mp3', 'opus', 'flac']);
const codecList = (values, allowed, fallback) => {
  const list = Array.isArray(values)
    ? [
        ...new Set(
          values
            .map((value) => String(value).trim().toLowerCase())
            .map((value) => (value === 'h265' ? 'hevc' : value))
            .filter((value) => allowed.has(value))
        ),
      ]
    : [];
  return list.length > 0 ? list : fallback;
};

/** Core playback capabilities for the HLS route, from the client's `hls` delivery capability (or none). */
export function hlsPlayerCapabilities(delivery = {}) {
  // H.264 first: Core picks the first listed codec for a video transcode.
  const videoCodecs = codecList(delivery?.video_codecs, HLS_VIDEO, ['h264']);
  if (!videoCodecs.includes('h264')) videoCodecs.push('h264');
  videoCodecs.sort((a, b) => (a === 'h264' ? -1 : b === 'h264' ? 1 : 0));
  const audioCodecs = codecList(delivery?.audio_decode_codecs, HLS_AUDIO, ['aac']);
  if (!audioCodecs.includes('aac')) audioCodecs.unshift('aac');
  return {
    ...NATIVE_PLAYER_CAPABILITIES,
    containers: ['hls'],
    videoCodecs,
    audioCodecs,
    subtitleFormats: ['webvtt'],
    hdrFormats: ['sdr'],
    allowRemux: true,
    allowTranscode: true,
  };
}

const enc = encodeURIComponent;
const sceneMediaPath = (sceneId, renditionId) =>
  `/api/v1/scenes/${enc(sceneId)}/renditions/${enc(renditionId)}/media`;
export { sceneMediaPath };

const coreCode = (body) => body?.error?.code || body?.code || '';

/** Throws the error a non-2xx JSON answer maps to (5xx → unavailable). */
function raise(operation, answer) {
  if (answer.status >= 500) throw new CoreUnavailableError(operation, { status: answer.status });
  throw new CoreRequestError(operation, answer.status, coreCode(answer.body));
}

/**
 * The scene's library, title and the rendition being played:
 * `{ libraryId, title, rendition: { container, videoCodec, audioCodec, hdrFormat, width, height, bitrate, durationMs } }`.
 * Throws CoreRequestError 404 when the scene is not visible or has no such rendition.
 */
export async function loadSceneRendition(core, sceneId, renditionId = null) {
  const operation = 'GET /api/v1/scenes/{id}';
  const answer = await core.json('GET', `/api/v1/scenes/${enc(sceneId)}`);
  if (answer.status !== 200 || !answer.body || typeof answer.body !== 'object')
    raise(operation, answer);
  const scene = answer.body;
  for (const edition of scene.editions ?? []) {
    for (const presentation of edition.presentations ?? []) {
      for (const rendition of presentation.renditions ?? []) {
        // Without a rendition id: the scene's first (its duration stands for the scene's).
        if (renditionId === null || String(rendition.id).toLowerCase() === renditionId) {
          return {
            libraryId: typeof scene.library?.id === 'string' ? scene.library.id.toLowerCase() : '',
            title: typeof scene.title === 'string' ? scene.title : '',
            rendition: {
              container: rendition.container ?? '',
              videoCodec: rendition.videoCodec ?? '',
              audioCodec: rendition.audioCodec ?? '',
              hdrFormat: rendition.hdrFormat ?? '',
              width: Number(rendition.width) || 0,
              height: Number(rendition.height) || 0,
              bitrate: Number(rendition.bitrate) || 0,
              durationMs: Number(rendition.durationMs) || 0,
            },
          };
        }
      }
    }
  }
  throw new CoreRequestError(operation, 404, 'rendition_not_found');
}

/**
 * Asks Core whether this user may play the original file (the media route's own policy check: original media
 * allowed, rendition classes, playback limits). Resolves `{ contentType }`; throws CoreRequestError 403/404.
 */
export async function checkOriginalMedia(core, sceneId, renditionId) {
  const operation = 'HEAD /api/v1/scenes/{id}/renditions/{rid}/media';
  const response = await core.request('HEAD', sceneMediaPath(sceneId, renditionId), {
    accept: '*/*',
  });
  await response.body?.cancel().catch(() => {});
  if (response.status >= 200 && response.status < 300) {
    return { contentType: response.headers.get('content-type') || '' };
  }
  if (response.status >= 500)
    throw new CoreUnavailableError(operation, { status: response.status });
  // A HEAD answer has no body: the status is the reason (403 original_media_denied_by_policy, 404 media_not_found).
  throw new CoreRequestError(
    operation,
    response.status,
    response.status === 403 ? 'original_media_denied_by_policy' : ''
  );
}

/**
 * Core's playback plan for this rendition, for its session id (Velvet's Now Playing). Null when Core has no plan
 * for these capabilities (409) or is unavailable: the app still plays the original. Throws CoreRequestError for
 * a policy refusal (403) or an unknown scene (404).
 */
export async function createCorePlaybackSession(core, sceneId, renditionId, startPositionMs) {
  const operation = 'POST /api/v1/scenes/{id}/playback-plans';
  let answer;
  try {
    answer = await core.json('POST', `/api/v1/scenes/${enc(sceneId)}/playback-plans`, {
      body: {
        renditionId,
        capabilities: NATIVE_PLAYER_CAPABILITIES,
        ...(startPositionMs > 0 ? { startPositionMs: Math.round(startPositionMs) } : {}),
      },
    });
  } catch (error) {
    if (error instanceof CoreUnavailableError) return null;
    throw error;
  }
  if (
    answer.status === 200 &&
    typeof answer.body?.sessionId === 'string' &&
    answer.body.sessionId
  ) {
    return { sessionId: answer.body.sessionId };
  }
  if (answer.status === 403 || answer.status === 404) raise(operation, answer);
  return null;
}

/**
 * A Core playback session that serves HLS (remux or transcode) for this rendition: `{ sessionId, intent,
 * startPositionMs, videoCodec, audioCodec, videoAction, audioAction }`. Null when Core has no route for these
 * capabilities (409) or is unavailable; throws CoreRequestError for a policy refusal (403) or unknown scene (404).
 */
export async function createCoreHlsSession(
  core,
  sceneId,
  renditionId,
  startPositionMs,
  capabilities
) {
  const operation = 'POST /api/v1/scenes/{id}/playback-plans';
  let answer;
  try {
    answer = await core.json('POST', `/api/v1/scenes/${enc(sceneId)}/playback-plans`, {
      body: {
        renditionId,
        capabilities,
        ...(startPositionMs > 0 ? { startPositionMs: Math.round(startPositionMs) } : {}),
      },
      timeoutMs: 30_000,
    });
  } catch (error) {
    if (error instanceof CoreUnavailableError) return null;
    throw error;
  }
  const body = answer.body;
  if (answer.status === 200 && typeof body?.sessionId === 'string' && body.sessionId) {
    if (body.intent === 'direct') {
      // Not an HLS package: end it so it does not linger in Now Playing.
      await revokeCoreSession(core, body.sessionId);
      return null;
    }
    const stream = body.streamPlan ?? {};
    return {
      sessionId: body.sessionId,
      intent: body.intent === 'remux' ? 'remux' : 'transcode',
      startPositionMs: Number(body.startPositionMs) || 0,
      videoCodec: stream.video?.outputCodec || stream.video?.sourceCodec || '',
      audioCodec: stream.audio?.outputCodec || stream.audio?.sourceCodec || '',
      videoAction: stream.video?.action || '',
      audioAction: stream.audio?.action || '',
      width: Number(body.rendition?.width) || 0,
      height: Number(body.rendition?.height) || 0,
    };
  }
  if (answer.status === 403 || answer.status === 404) raise(operation, answer);
  return null;
}

/** Core's HLS master playlist or one of its resources (playlist, init segment, segment) for a session. */
export function corePlaybackResourcePath(coreSessionId, resourceId = null) {
  const base = `/api/v1/playback-sessions/${enc(coreSessionId)}`;
  return resourceId === null ? `${base}/master.m3u8` : `${base}/resources/${enc(resourceId)}`;
}

/** The user's resume position for the scene in ms; 0 when there is none or user data is unavailable. */
export async function readResumeMs(core, libraryId, sceneId) {
  if (!libraryId) return 0;
  try {
    const answer = await core.json(
      'GET',
      `/api/v1/libraries/${enc(libraryId)}/scenes/${enc(sceneId)}/resume`,
      {
        timeoutMs: WRITE_TIMEOUT_MS,
      }
    );
    const position = Number(answer.body?.positionMs);
    return answer.status === 200 && Number.isFinite(position) && position > 0 ? position : 0;
  } catch {
    return 0;
  }
}

const validGenerations = (value) =>
  value &&
  typeof value === 'object' &&
  Object.values(value).every((item) => Number.isSafeInteger(item))
    ? value
    : null;

/** The account's clear generations (`{ resume, history, ... }`), or null. */
export async function readClearGenerations(core) {
  try {
    const answer = await core.json('GET', '/api/v1/user-data', { timeoutMs: WRITE_TIMEOUT_MS });
    return answer.status === 200 ? validGenerations(answer.body?.clearGenerations) : null;
  } catch {
    return null;
  }
}

/**
 * One user-data write with the category's clear generation (kept on `state.generations`): 'saved', 'dropped'
 * (Core refused it because the category was cleared since: the generation is updated, the write is not retried,
 * as Velvet's web does), 'unavailable' (no user data) or 'failed' (`state.lastFailure` = status).
 */
async function userDataWrite(core, state, category, method, path, body) {
  for (let attempt = 0; attempt < 2; attempt += 1) {
    if (!state.generations) state.generations = await readClearGenerations(core);
    const generation = state.generations?.[category];
    if (!Number.isSafeInteger(generation)) return 'unavailable';
    let answer;
    try {
      answer = await core.json(method, path, {
        query: { clearGeneration: generation },
        ...(body === undefined ? {} : { body }),
        timeoutMs: WRITE_TIMEOUT_MS,
      });
    } catch {
      state.lastFailure = 'unreachable';
      return 'failed';
    }
    if (answer.status >= 200 && answer.status < 300) return 'saved';
    const code = coreCode(answer.body);
    if (answer.status === 409 && code === 'user_data_erased') {
      state.generations = validGenerations(answer.body?.error?.details?.clearGenerations) ?? null;
      return 'dropped';
    }
    if (answer.status === 428) {
      state.generations = null;
      continue;
    }
    if (answer.status === 503 && code === 'user_data_unavailable') return 'unavailable';
    // A finished resume point that is already gone is not a failure.
    if (answer.status === 404 && method === 'DELETE') return 'saved';
    state.lastFailure = answer.status;
    return 'failed';
  }
  return 'failed';
}

/** PUT or DELETE (watched) the scene's resume point. */
export function writeResume(core, state, { libraryId, sceneId, positionMs, durationMs }) {
  if (!libraryId || !(durationMs > 0)) return Promise.resolve('unavailable');
  const path = `/api/v1/libraries/${enc(libraryId)}/scenes/${enc(sceneId)}/resume`;
  const position = Math.min(Math.max(0, Math.round(positionMs)), Math.round(durationMs));
  if (position >= durationMs * WATCHED_FRACTION)
    return userDataWrite(core, state, 'resume', 'DELETE', path);
  return userDataWrite(core, state, 'resume', 'PUT', path, {
    positionMs: position,
    durationMs: Math.round(durationMs),
  });
}

/** PUT a viewing-history entry: `plays` 1 when a play starts, 0 for the watched-so-far update at stop. */
export function writeHistory(core, state, { sceneId, plays, watchedSeconds, durationMs, title }) {
  return userDataWrite(core, state, 'history', 'PUT', `/api/v1/history/${enc(sceneId)}`, {
    plays,
    watchedSeconds: Math.max(0, Math.round(watchedSeconds * 1000) / 1000),
    ...(durationMs > 0 ? { durationSeconds: Math.round(durationMs) / 1000 } : {}),
    ...(title ? { title: title.slice(0, 300) } : {}),
  });
}

/**
 * Reports the Core playback session's activity (Now Playing's position): `kind` 'started' | 'progress' |
 * 'stopped', in Core's order (a progress before any start is sent as the start). `state.coreActivity` holds the
 * last accepted `{ sequence, kind }`. Returns true when Core took it.
 */
export async function recordActivity(core, state, kind, positionSeconds) {
  if (!state.coreSessionId || !(state.durationMs > 0)) return false;
  const current = state.coreActivity ?? { sequence: 0, kind: '' };
  if (current.kind === 'stopped') return false;
  let next = kind;
  if (current.kind === '') {
    if (kind === 'stopped') return false;
    next = 'started';
  } else if (kind === 'started') {
    next = 'progress';
  }
  const positionMs = Math.min(
    Math.max(0, Math.round(positionSeconds * 1000)),
    Math.round(state.durationMs)
  );
  try {
    const answer = await core.json(
      'POST',
      `/api/v1/playback-sessions/${enc(state.coreSessionId)}/activity`,
      {
        body: {
          eventId: crypto.randomUUID(),
          sequence: current.sequence + 1,
          kind: next,
          positionMs,
          durationMs: Math.round(state.durationMs),
          playbackRate: 1,
          reason: 'protocol',
        },
        timeoutMs: WRITE_TIMEOUT_MS,
      }
    );
    if (answer.status !== 200) {
      state.lastFailure = answer.status;
      return false;
    }
    state.coreActivity = { sequence: current.sequence + 1, kind: next };
    return true;
  } catch {
    state.lastFailure = 'unreachable';
    return false;
  }
}

/** Ends the Core playback session (Now Playing drops it; the play log closes the viewing). */
export async function revokeCoreSession(core, coreSessionId) {
  if (!coreSessionId) return true;
  try {
    const answer = await core.json('DELETE', `/api/v1/playback-sessions/${enc(coreSessionId)}`, {
      timeoutMs: WRITE_TIMEOUT_MS,
    });
    return (answer.status >= 200 && answer.status < 300) || answer.status === 404;
  } catch {
    return false;
  }
}
