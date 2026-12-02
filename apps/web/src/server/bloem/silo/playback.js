import crypto from 'node:crypto';
import { Readable } from 'node:stream';

import express from 'express';

import { CoreUnavailableError } from './core.js';
import { createFileIndex } from './fileIndex.js';
import { contentIds } from './ids.js';
import {
  checkOriginalMedia,
  corePlaybackResourcePath,
  createCoreHlsSession,
  createCorePlaybackSession,
  hlsPlayerCapabilities,
  loadSceneRendition,
  readResumeMs,
  recordActivity,
  revokeCoreSession,
  sceneMediaPath,
  writeHistory,
  writeResume,
} from './playbackCore.js';
import {
  buildHlsPlan,
  buildPlan,
  capabilitiesDocument,
  chooseDelivery,
  controlCapabilitiesDocument,
  deliveryCapability,
  dynamicRange,
  playableDecision,
  siloContainer,
  subtitlePolicy,
  terminalDecision,
} from './playbackPlan.js';
import {
  LIVE_MS,
  PlaybackStoreError,
  RECORD_TTL_SECONDS,
  createPlaybackSessions,
  isSessionId,
  sessionEnded,
} from './playbackSessions.js';
import { sendProblem } from './problem.js';
import { CoreRequestError } from './userCore.js';

// Bloem: the Silo client apps' playback (step 3 of docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md),
// Silo's playback protocol v3 over /api/v2 (docs/bloem/silo-client-api-survey.md, "Playback"):
//
//   GET  /api/v2/playback/capabilities                  protocol 3, the four required features, original_http
//   POST /api/v2/playback/start                         201 decision: an original_http plan
//   GET|HEAD /api/v2/stream/{sid}                       the original file, from Core, with Range
//   GET|HEAD /api/v2/playback/transcode/{sid}/master.m3u8 Core's HLS package (remux or transcode), and its
//            …/segment/{name}                            playlists and segments
//   POST /api/v2/playback/{sid}/progress                sequenced samples → Velvet resume + Now Playing
//   DELETE /api/v2/playback/{sid}                       stop (JSON body) → final resume/history, Core session ends
//   POST /api/v2/playback/{sid}/replan                  the same plan again, or terminal when it already failed
//   POST /api/v2/playback/route-events                  202, dropped
//   GET  /api/v2/playback/sessions/control/capabilities not configured
//   POST /api/v2/sync/progress                          resume writes
//
// Every Core call runs as the app's signed-in user (req.siloUser.core, userCore.js): Velvet's client policy,
// Now Playing, play log, resume and history are that user's. The façade asks Core for a playback plan only for
// the Core playback session (Now Playing); the app always plays the original file through /api/v2/stream/{sid},
// which proxies Core's GET /api/v1/scenes/{id}/renditions/{rid}/media as the owner. Clients that negotiate
// header_authenticated_media_v1 (Apple) get the bare URL and send their bearer; the others (Android, Roku) get a
// signed `?st=` (playbackSessions.js) and may also send the bearer.
//
// The route: the original file when the client's playback context says it plays the file's container and
// codecs (or says nothing about itself); otherwise, when it has an HLS delivery, Core's HLS package (a Core
// playback session with HLS-only capabilities, so Core remuxes or transcodes). A failed original plan is
// replanned onto HLS once; a failed HLS plan is terminal.
//
// Never logged: tokens, credentials, stream references, client addresses.

const INSTALLATION_FALLBACK = 'velvet';
const ATTEMPT_ID = /^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$/;
const STOP_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const DECIMAL = /^[1-9][0-9]{0,9}$/;
// Resume and Now Playing writes at most this often while playing; a pause or resume writes at once.
export const PERSIST_INTERVAL_MS = 10_000;
// Core must answer a media request's headers within this; the body then streams as long as the player reads.
export const MEDIA_HEADERS_TIMEOUT_MS = 20_000;
const MEDIA_STREAM_TIMEOUT_MS = 6 * 3600 * 1000;
const START_WAIT_MS = 3_000;
// A failed HLS package is replaced at most this often per session.
const MAX_HLS_RESTARTS = 2;
// A seek this far before a transcode's start needs a package from that point.
const SEEK_SLACK_MS = 2_000;
const MAX_OWNER_CORES = 1_000;
const MEDIA_REQUEST_HEADERS = ['range', 'if-range', 'if-none-match', 'if-modified-since'];
const MEDIA_RESPONSE_HEADERS = [
  'content-type',
  'content-length',
  'content-range',
  'accept-ranges',
  'etag',
  'last-modified',
];

const passThrough = (req, res, next) => next();
const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

/** The owner key of a signed-in Silo user: Velvet's account digest (identity.js), else the subject. */
export function ownerOf(siloUser) {
  const identity = siloUser?.identity ?? {};
  const value = identity.accountDigest || identity.subject || siloUser?.credential?.username || '';
  return typeof value === 'string' ? value : '';
}

/** JSON with sorted keys, for the start idempotency digest. */
function stableJson(value) {
  if (Array.isArray(value)) return `[${value.map(stableJson).join(',')}]`;
  if (value && typeof value === 'object') {
    return `{${Object.keys(value)
      .sort()
      .map((key) => `${JSON.stringify(key)}:${stableJson(value[key])}`)
      .join(',')}}`;
  }
  return JSON.stringify(value ?? null);
}

const nonNegative = (value) => typeof value === 'number' && Number.isFinite(value) && value >= 0;
const positiveSequence = (value) => Number.isSafeInteger(value) && value > 0;

/** `{ sequence, position, is_paused }` from a body, or null when malformed. */
function readSample(body) {
  if (!positiveSequence(body.sequence) || !nonNegative(body.position)) return null;
  if (body.is_paused !== undefined && typeof body.is_paused !== 'boolean') return null;
  return { sequence: body.sequence, position: body.position, is_paused: body.is_paused === true };
}

const sameSample = (a, b) =>
  a.sequence === b.sequence && a.position === b.position && a.is_paused === b.is_paused;

/** express.json whose refusals are problem documents. */
function jsonBody(limit) {
  const parse = express.json({ limit });
  return (req, res, next) =>
    parse(req, res, (error) => {
      if (!error) return next();
      if (error.status === 413) return sendProblem(res, 413, 'payload_too_large');
      return sendProblem(res, 400, 'malformed_request', 'The request body is not valid JSON.');
    });
}

export function registerPlaybackRoutes(router, deps) {
  const {
    requireSiloUser,
    store,
    ids,
    userCore,
    tokenKey,
    serverId,
    logger,
    rateLimiter = passThrough,
    now = Date.now,
  } = deps ?? {};
  if (
    typeof requireSiloUser !== 'function' ||
    !store ||
    !ids ||
    typeof tokenKey !== 'string' ||
    !tokenKey
  )
    return;

  const installationId =
    typeof serverId === 'string' && serverId ? serverId : INSTALLATION_FALLBACK;
  const sessions = deps.playbackSessions ?? createPlaybackSessions({ store, tokenKey, now });
  const files = deps.fileIndex ?? createFileIndex({ store, ids });
  // The owner's Core client per live session, for media requests that carry only `st`: kept from the start (and
  // refreshed by any bearer request), so this process needs no credential round trip. After a restart the
  // session's sealed credential stands in.
  const ownerCores = new Map();
  const rememberCore = (sid, core) => {
    if (!core) return;
    ownerCores.delete(sid);
    ownerCores.set(sid, core);
    if (ownerCores.size > MAX_OWNER_CORES) ownerCores.delete(ownerCores.keys().next().value);
  };
  const small = jsonBody('16kb');
  const large = jsonBody('256kb');

  const log = (level, message, fields) => {
    try {
      logger?.[level]?.(message, fields);
    } catch {
      // Logging never changes an answer.
    }
  };

  /** Maps a thrown error to a problem answer (store and Core failures are 503). */
  const fail = (res, error, operation) => {
    if (res.headersSent) {
      res.destroy();
      return undefined;
    }
    if (error instanceof PlaybackStoreError) {
      log('error', 'Silo playback: the store (Valkey) failed', { operation });
      return sendProblem(res, 503, 'dependency_unavailable', 'Playback is unavailable right now.');
    }
    if (error instanceof CoreUnavailableError) {
      log('error', 'Silo playback: Velvet Core did not answer', {
        operation,
        ...(error.status ? { status: error.status } : {}),
        ...(error.reason ? { reason: error.reason } : {}),
      });
      return sendProblem(res, 503, 'dependency_unavailable', 'Velvet is unavailable right now.');
    }
    if (error instanceof CoreRequestError) {
      if (error.status === 404)
        return sendProblem(res, 404, 'not_found', 'This file was not found.');
      if (error.status === 403) {
        return sendProblem(
          res,
          403,
          'permission_denied',
          "Velvet's playback policy does not allow this account to play this file here."
        );
      }
      if (error.status === 401)
        return sendProblem(res, 401, 'invalid_token', 'Sign in again to play.');
      log('error', 'Silo playback: Velvet Core refused a request', {
        operation,
        status: error.status,
      });
      return sendProblem(res, 500, 'internal_error');
    }
    log('error', 'Silo playback failed', { operation, reason: error?.name || 'error' });
    return sendProblem(res, 500, 'internal_error');
  };

  const handle = (operation, fn) => async (req, res) => {
    try {
      await fn(req, res);
    } catch (error) {
      fail(res, error, operation);
    }
  };

  const installationChanged = (res) =>
    sendProblem(
      res,
      409,
      'installation_changed',
      'Playback installation changed; read the capabilities again.'
    );

  /** The stream reference for a session's plan ('' for header-authenticated clients). */
  const tokenFor = (session) =>
    session.headerAuth
      ? ''
      : sessions.streamToken(session.id, session.createdAt + RECORD_TTL_SECONDS * 1000);

  const planFor = (session, playerStartSeconds) =>
    (session.delivery === 'hls' ? buildHlsPlan : buildPlan)(session, {
      playerStartSeconds,
      streamToken: tokenFor(session),
    });

  /** A live session this user owns, or null (unknown, another account's). */
  async function ownedSession(req, sid) {
    if (!isSessionId(sid)) return null;
    const session = await sessions.get(sid);
    return session && session.owner === ownerOf(req.siloUser) ? session : null;
  }

  const warnPersist = (operation, state) => {
    if (state.lastFailure !== undefined) {
      log('warn', 'Silo playback: a Velvet user-data write failed', {
        operation,
        status: state.lastFailure,
      });
      delete state.lastFailure;
    }
  };

  /** Writes the latest sample to Velvet: resume point and Now Playing position. */
  async function persistProgress(core, session, { force = false } = {}) {
    const sample = session.last;
    if (!sample) return;
    const due = force || now() - (session.persistedAt ?? 0) >= PERSIST_INTERVAL_MS;
    if (!due) return;
    session.persistedAt = now();
    session.persistedPaused = sample.is_paused;
    if (session.progressPersistence !== 'client') {
      await writeResume(core, session, {
        libraryId: session.libraryId,
        sceneId: session.sceneId,
        positionMs: sample.position * 1000,
        durationMs: session.durationMs,
      });
    }
    await recordActivity(core, session, 'progress', sample.position);
    warnPersist('progress', session);
  }

  // ---- capabilities ----

  router.get('/api/v2/playback/capabilities', rateLimiter, requireSiloUser, (req, res) => {
    const { body, etag } = capabilitiesDocument(installationId);
    res.set('Cache-Control', 'private, no-cache');
    res.set('ETag', etag);
    if (req.headers['if-none-match'] === etag) return res.status(304).end();
    return res.json(body);
  });

  router.get(
    '/api/v2/playback/sessions/control/capabilities',
    rateLimiter,
    requireSiloUser,
    (req, res) => {
      res.set('Cache-Control', 'no-store');
      res.json(controlCapabilitiesDocument());
    }
  );

  // ---- start ----

  /** Waits for the session another request of the same attempt is creating. */
  async function awaitSession(sid) {
    // Real time: this waits on another request, not on the session clock.
    const deadline = Date.now() + START_WAIT_MS;
    for (;;) {
      const session = await sessions.get(sid);
      if (session || Date.now() >= deadline) return session;
      await delay(100);
    }
  }

  router.post(
    '/api/v2/playback/start',
    rateLimiter,
    requireSiloUser,
    large,
    handle('start', async (req, res) => {
      const body =
        req.body && typeof req.body === 'object' && !Array.isArray(req.body) ? req.body : {};
      res.set('Cache-Control', 'no-store');
      if (typeof body.installation_id !== 'string' || !body.installation_id) {
        return sendProblem(res, 422, 'validation_failed', 'installation_id is required.');
      }
      if (body.installation_id !== installationId) return installationChanged(res);
      if (body.protocol_version !== undefined && body.protocol_version !== 3) {
        return sendProblem(res, 422, 'validation_failed', 'protocol_version must be 3.');
      }
      const fileId = typeof body.file_id === 'number' ? String(body.file_id) : body.file_id;
      if (typeof fileId !== 'string' || !DECIMAL.test(fileId)) {
        return sendProblem(res, 422, 'validation_failed', 'file_id must be a decimal id.');
      }
      const attemptId = body.playback_attempt_id;
      if (typeof attemptId !== 'string' || !ATTEMPT_ID.test(attemptId)) {
        return sendProblem(res, 422, 'validation_failed', 'playback_attempt_id is invalid.');
      }
      if (
        body.start_position !== undefined &&
        body.start_position !== null &&
        !nonNegative(body.start_position)
      ) {
        return sendProblem(
          res,
          422,
          'validation_failed',
          'start_position must be a non-negative number.'
        );
      }

      const owner = ownerOf(req.siloUser);
      if (!owner) return sendProblem(res, 401, 'authentication_required');
      const requestDigest = crypto.createHash('sha256').update(stableJson(body)).digest('hex');
      const sid = sessions.newId();
      const claim = { sid, digest: requestDigest };

      if (!(await sessions.claimAttempt(owner, attemptId, claim))) {
        // A retried start: the stored decision, or the attempt's end.
        const existing = await sessions.readAttempt(owner, attemptId);
        if (!existing || existing.digest !== requestDigest) {
          return sendProblem(
            res,
            409,
            'idempotency_conflict',
            'This playback attempt was started with another request.'
          );
        }
        const session = await awaitSession(existing.sid);
        if (!session)
          return sendProblem(res, 409, 'conflict', 'This playback attempt is still starting.');
        if (sessionEnded(session, now())) {
          return res
            .status(201)
            .json(
              terminalDecision(
                null,
                'session_expired',
                'This playback session has ended. Start again.',
                true
              )
            );
        }
        return res
          .status(201)
          .json(playableDecision(session.id, planFor(session, session.startPosition)));
      }

      try {
        const file = await files.resolve(fileId);
        // A file id minted without its scene (fileIndex.js) cannot be played: Core serves media per scene.
        if (!file?.sceneId) throw new CoreRequestError('resolve file', 404, 'file_not_found');
        const core = req.siloUser.core;
        const scene = await loadSceneRendition(core, file.sceneId, file.renditionId);
        const { container, mimeType } = siloContainer(scene.rendition.container);
        const hlsDelivery = deliveryCapability(body, 'hls');
        const hlsCapabilities = hlsDelivery?.enabled ? hlsPlayerCapabilities(hlsDelivery) : null;
        let route = chooseDelivery(body, {
          container,
          videoCodec: scene.rendition.videoCodec,
          audioCodec: scene.rendition.audioCodec,
        });
        // Velvet's client policy for the original file, before the app is told to play it. A refusal still
        // leaves the HLS package when the client has one.
        let media = null;
        if (route === 'original') {
          try {
            media = await checkOriginalMedia(core, file.sceneId, file.renditionId);
          } catch (error) {
            if (!(error instanceof CoreRequestError && error.status === 403 && hlsCapabilities))
              throw error;
            route = 'hls';
          }
        }
        const libraryId = scene.libraryId || file.libraryId;
        const startMs = nonNegative(body.start_position)
          ? body.start_position * 1000
          : await readResumeMs(core, libraryId, file.sceneId);
        let hls = null;
        if (route === 'hls') {
          hls = await createCoreHlsSession(
            core,
            file.sceneId,
            file.renditionId,
            startMs,
            hlsCapabilities ?? hlsPlayerCapabilities()
          );
          if (!hls) {
            // No package: the original after all, if the policy allows it.
            media ??= await checkOriginalMedia(core, file.sceneId, file.renditionId);
            route = 'original';
          }
        }
        const coreSession =
          route === 'original'
            ? await createCorePlaybackSession(core, file.sceneId, file.renditionId, startMs)
            : null;

        const clientFeatures = Array.isArray(body.client_features) ? body.client_features : [];
        const created = now();
        const durationMs = scene.rendition.durationMs;
        const startPosition =
          durationMs > 0 ? Math.min(startMs, durationMs) / 1000 : startMs / 1000;
        const session = {
          v: 1,
          id: sid,
          owner,
          credential: sessions.sealCredential(req.siloUser.credential),
          installationId,
          attemptId,
          fileId,
          renditionId: file.renditionId,
          sceneId: file.sceneId,
          libraryId,
          title: scene.title,
          durationMs,
          media: {
            container,
            mimeType: mimeType || media?.contentType.split(';')[0].trim() || null,
            videoCodec: scene.rendition.videoCodec,
            audioCodec: scene.rendition.audioCodec,
            hdrFormat:
              dynamicRange(scene.rendition.hdrFormat) === 'sdr' ? '' : scene.rendition.hdrFormat,
            width: scene.rendition.width,
            height: scene.rendition.height,
            bitrate: scene.rendition.bitrate,
          },
          headerAuth: clientFeatures.includes('header_authenticated_media_v1'),
          delivery: route,
          hls,
          hlsCapabilities,
          progressPersistence: body.progress_persistence === 'client' ? 'client' : 'server',
          subtitlePolicy: subtitlePolicy(body.subtitle_fidelity_preference),
          startPosition,
          maxPosition: startPosition,
          coreSessionId: hls?.sessionId ?? coreSession?.sessionId ?? null,
          coreActivity: { sequence: 0, kind: '' },
          generations: null,
          last: null,
          persistedAt: 0,
          liveUntil: created + LIVE_MS,
          createdAt: created,
          stopped: null,
        };
        // Velvet's Now Playing and history see the play start.
        await recordActivity(core, session, 'started', startPosition);
        if (session.progressPersistence !== 'client') {
          await writeHistory(core, session, {
            sceneId: session.sceneId,
            plays: 1,
            watchedSeconds: startPosition,
            durationMs,
            title: session.title,
          });
        }
        warnPersist('start', session);
        await sessions.save(session);
        rememberCore(sid, core);
        return void res.status(201).json(playableDecision(sid, planFor(session, startPosition)));
      } catch (error) {
        await sessions.releaseAttempt(owner, attemptId, claim);
        throw error;
      }
    })
  );

  // ---- media ----

  /** `st` (any client) or the bearer of the session's owner. */
  const streamAuth = (req, res, next) => {
    if (!isSessionId(req.params.sid)) return sendProblem(res, 404, 'not_found');
    const st = typeof req.query?.st === 'string' ? req.query.st : '';
    if (st) {
      if (sessions.verifyStreamToken(st, req.params.sid)) return next();
      return sendProblem(res, 401, 'invalid_token', 'The stream reference is not valid.');
    }
    return requireSiloUser(req, res, next);
  };

  /** The live session a media request names, or a sent problem (null). */
  async function mediaSession(req, res) {
    const sid = req.params.sid;
    const session = await sessions.get(sid);
    if (!session || (req.siloUser && session.owner !== ownerOf(req.siloUser))) {
      sendProblem(res, 404, 'not_found');
      return null;
    }
    if (sessionEnded(session, now())) {
      sendProblem(res, 410, 'playback_session_ended', 'This playback session has ended.');
      return null;
    }
    return session;
  }

  /** The owner's Core client for a media request: its bearer, else this process's, else the sealed credential. */
  function mediaCore(req, session) {
    const sid = session.id;
    let core = req.siloUser?.core ?? null;
    if (core) rememberCore(sid, core);
    else core = ownerCores.get(sid) ?? null;
    if (!core) {
      const credential = sessions.openCredential(session.credential);
      if (credential && userCore?.forCredential) {
        core = userCore.forCredential(credential, { source: req.ip });
        rememberCore(sid, core);
      }
    }
    return core;
  }

  /**
   * Core's answer to a media request, once its headers arrive (MEDIA_HEADERS_TIMEOUT_MS); undefined when the
   * client hung up first. Non-success statuses become a problem answer or a thrown error (null returned).
   */
  async function fetchMedia(req, res, core, path, operation) {
    const headers = {};
    for (const name of MEDIA_REQUEST_HEADERS) {
      if (typeof req.headers[name] === 'string') headers[name] = req.headers[name];
    }
    const method = req.method === 'HEAD' ? 'HEAD' : 'GET';
    let clientGone = false;
    res.once('close', () => {
      clientGone = true;
    });
    const pending = core.request(method, path, {
      headers,
      accept: '*/*',
      timeoutMs: MEDIA_STREAM_TIMEOUT_MS,
    });
    let timer;
    const timeout = new Promise((resolve) => {
      timer = setTimeout(() => resolve(null), MEDIA_HEADERS_TIMEOUT_MS);
    });
    let upstream;
    try {
      upstream = await Promise.race([pending, timeout]);
    } finally {
      clearTimeout(timer);
    }
    if (!upstream || clientGone) {
      // Too slow, or nobody is listening: drop Core's answer whenever it arrives.
      pending.then((late) => late?.body?.cancel().catch(() => {})).catch(() => {});
      if (clientGone) return undefined;
      throw new CoreUnavailableError(operation, { reason: 'timeout' });
    }
    const status = upstream.status;
    if (status !== 200 && status !== 206 && status !== 304) {
      await upstream.body?.cancel().catch(() => {});
      if (status === 416) {
        const range = upstream.headers.get('content-range');
        if (range) res.set('Content-Range', range);
        sendProblem(res, 416, 'range_not_satisfiable');
        return null;
      }
      if (status >= 500) throw new CoreUnavailableError(operation, { status });
      throw new CoreRequestError(operation, status, '');
    }
    return upstream;
  }

  /** Copies Core's media answer to the client; the body streams as long as the player reads. */
  async function pipeMedia(req, res, upstream, { cache = 'private, no-store' } = {}) {
    const status = upstream.status;
    res.status(status);
    for (const name of MEDIA_RESPONSE_HEADERS) {
      const value = upstream.headers.get(name);
      if (value) res.setHeader(name, value);
    }
    res.setHeader('Cache-Control', cache);
    if (req.method === 'HEAD' || status === 304 || !upstream.body) {
      await upstream.body?.cancel().catch(() => {});
      return void res.end();
    }
    const body = Readable.fromWeb(upstream.body);
    await new Promise((resolve) => {
      const finish = () => resolve();
      // The player hung up (seek, stop): cancel Core's body so its read stops too.
      res.once('close', () => {
        if (!res.writableFinished) body.destroy();
        finish();
      });
      body.once('error', () => {
        res.destroy();
        finish();
      });
      body.pipe(res);
    });
  }

  const serveStream = handle('stream', async (req, res) => {
    const session = await mediaSession(req, res);
    if (!session) return;
    const core = mediaCore(req, session);
    if (!core) return void sendProblem(res, 401, 'invalid_token', 'Sign in again to play.');
    const upstream = await fetchMedia(
      req,
      res,
      core,
      sceneMediaPath(session.sceneId, session.renditionId),
      'GET media'
    );
    if (!upstream) return;
    if (upstream.status !== 304 && !upstream.headers.get('accept-ranges'))
      res.setHeader('Accept-Ranges', 'bytes');
    await pipeMedia(req, res, upstream);
  });

  router.head('/api/v2/stream/:sid', rateLimiter, streamAuth, serveStream);
  router.get('/api/v2/stream/:sid', rateLimiter, streamAuth, serveStream);

  // ---- HLS ----

  const MAX_PLAYLIST_BYTES = 8 * 1024 * 1024;
  const CORE_RESOURCE =
    /\/api\/v1\/playback-sessions\/([^/\s"'?#]+)\/resources\/([^/\s"'?#]+)(\?[^\s"'#]*)?/g;
  const SEGMENT_NAME = /^[A-Za-z0-9_-][A-Za-z0-9._-]{0,199}$/;

  /**
   * Points Core's resource URLs at this session's segment route (with the stream reference when it has one).
   * Core's I-frame variant goes: it names its codecs and resolution while the main variant does not, so Media3
   * (Android) keeps only the "known video" I-frame variant and fails to start (no non-trick-play track).
   */
  function rewritePlaylist(text, session) {
    const token = tokenFor(session);
    return text
      .split('\n')
      .filter((line) => !line.startsWith('#EXT-X-I-FRAME-STREAM-INF'))
      .join('\n')
      .replace(CORE_RESOURCE, (match, coreSid, resourceId) =>
        coreSid === session.coreSessionId
          ? `/api/v2/playback/transcode/${session.id}/segment/${resourceId}${
              token ? `?st=${encodeURIComponent(token)}` : ''
            }`
          : match
      );
  }

  const serveHls = (operation, resourceOf) =>
    handle(operation, async (req, res) => {
      const session = await mediaSession(req, res);
      if (!session) return;
      if (session.delivery !== 'hls' || !session.coreSessionId)
        return void sendProblem(res, 404, 'not_found');
      const resourceId = resourceOf(req);
      if (resourceId === undefined) return void sendProblem(res, 404, 'not_found');
      const core = mediaCore(req, session);
      if (!core) return void sendProblem(res, 401, 'invalid_token', 'Sign in again to play.');
      const upstream = await fetchMedia(
        req,
        res,
        core,
        corePlaybackResourcePath(session.coreSessionId, resourceId),
        `GET ${operation}`
      );
      if (!upstream) return;
      const type = upstream.headers.get('content-type') || '';
      const playlist =
        /mpegurl/i.test(type) || resourceId === null || /\.m3u8$/i.test(resourceId ?? '');
      if (!playlist || req.method === 'HEAD' || upstream.status !== 200 || !upstream.body) {
        return void (await pipeMedia(req, res, upstream, {
          cache: playlist ? 'private, no-store' : 'private, max-age=300',
        }));
      }
      const declared = Number(upstream.headers.get('content-length') || 0);
      if (declared > MAX_PLAYLIST_BYTES) {
        await upstream.body.cancel().catch(() => {});
        throw new CoreUnavailableError(`GET ${operation}`, { reason: 'playlist_too_large' });
      }
      const text = await upstream.text();
      if (Buffer.byteLength(text) > MAX_PLAYLIST_BYTES)
        throw new CoreUnavailableError(`GET ${operation}`, { reason: 'playlist_too_large' });
      res.status(200);
      res.setHeader('Content-Type', type || 'application/vnd.apple.mpegurl');
      res.setHeader('Cache-Control', 'private, no-store');
      return void res.send(rewritePlaylist(text, session));
    });

  const serveMaster = serveHls('hls master', () => null);
  const serveSegment = serveHls('hls segment', (req) =>
    SEGMENT_NAME.test(req.params.name) ? req.params.name : undefined
  );
  router.head('/api/v2/playback/transcode/:sid/master.m3u8', rateLimiter, streamAuth, serveMaster);
  router.get('/api/v2/playback/transcode/:sid/master.m3u8', rateLimiter, streamAuth, serveMaster);
  router.head(
    '/api/v2/playback/transcode/:sid/segment/:name',
    rateLimiter,
    streamAuth,
    serveSegment
  );
  router.get(
    '/api/v2/playback/transcode/:sid/segment/:name',
    rateLimiter,
    streamAuth,
    serveSegment
  );

  // ---- progress, stop, replan ----

  router.post('/api/v2/playback/route-events', rateLimiter, requireSiloUser, large, (req, res) => {
    const eventId =
      typeof req.body?.event_id === 'string' && req.body.event_id
        ? req.body.event_id
        : crypto.randomUUID();
    res.set('Cache-Control', 'no-store');
    res.status(202).json({ event_id: eventId, outcome: 'accepted' });
  });

  router.post(
    '/api/v2/playback/:sid/progress',
    rateLimiter,
    requireSiloUser,
    small,
    handle('progress', async (req, res) => {
      const body = req.body && typeof req.body === 'object' ? req.body : {};
      res.set('Cache-Control', 'no-store');
      if (typeof body.installation_id !== 'string' || !body.installation_id) {
        return void sendProblem(res, 422, 'validation_failed', 'installation_id is required.');
      }
      if (body.installation_id !== installationId) return void installationChanged(res);
      const sample = readSample(body);
      if (!sample) {
        return void sendProblem(
          res,
          422,
          'validation_failed',
          'sequence, position and is_paused are required.'
        );
      }
      const sid = req.params.sid;
      if (!isSessionId(sid)) return void sendProblem(res, 404, 'not_found');
      await sessions.withLock(sid, async () => {
        const session = await ownedSession(req, sid);
        if (!session || sessionEnded(session, now())) {
          return void sendProblem(res, 404, 'not_found', 'This playback session is not active.');
        }
        const last = session.last;
        if (last && sample.sequence < last.sequence) {
          return void res.json({ outcome: 'stale_sample', accepted: last });
        }
        if (last && sample.sequence === last.sequence) {
          if (!sameSample(sample, last)) {
            return void sendProblem(
              res,
              409,
              'progress_conflict',
              'This sample was already sent with other values.'
            );
          }
          return void res.json({ outcome: 'replayed', accepted: last });
        }
        const toggled = session.persistedPaused !== sample.is_paused;
        session.last = sample;
        session.maxPosition = Math.max(session.maxPosition ?? 0, sample.position);
        session.liveUntil = now() + LIVE_MS;
        await persistProgress(req.siloUser.core, session, {
          force: toggled || !session.persistedAt,
        });
        await sessions.save(session);
        return void res.json({ outcome: 'applied', accepted: sample });
      });
    })
  );

  router.delete(
    '/api/v2/playback/:sid',
    rateLimiter,
    requireSiloUser,
    small,
    handle('stop', async (req, res) => {
      const body = req.body && typeof req.body === 'object' ? req.body : {};
      res.set('Cache-Control', 'no-store');
      if (
        typeof body.installation_id === 'string' &&
        body.installation_id &&
        body.installation_id !== installationId
      ) {
        return void installationChanged(res);
      }
      if (typeof body.stop_id !== 'string' || !STOP_ID.test(body.stop_id)) {
        return void sendProblem(res, 422, 'validation_failed', 'stop_id must be a UUID.');
      }
      const hasSample = body.sequence !== undefined || body.position !== undefined;
      const sample = hasSample ? readSample(body) : null;
      if (hasSample && !sample) {
        return void sendProblem(
          res,
          422,
          'validation_failed',
          'sequence and position go together.'
        );
      }
      const sid = req.params.sid;
      if (!isSessionId(sid)) return void sendProblem(res, 404, 'not_found');
      await sessions.withLock(sid, async () => {
        const session = await ownedSession(req, sid);
        if (!session)
          return void sendProblem(res, 404, 'not_found', 'This playback session was not found.');
        if (session.stopped) {
          return void res.json({
            outcome: 'replayed',
            stop_id: session.stopped.stop_id,
            ...(session.stopped.accepted ? { accepted: session.stopped.accepted } : {}),
          });
        }
        if (sample && (!session.last || sample.sequence > session.last.sequence))
          session.last = sample;
        const accepted = session.last;
        const position = accepted?.position ?? session.startPosition ?? 0;
        session.maxPosition = Math.max(session.maxPosition ?? 0, position);
        const core = req.siloUser.core;
        if (session.progressPersistence !== 'client') {
          await writeResume(core, session, {
            libraryId: session.libraryId,
            sceneId: session.sceneId,
            positionMs: position * 1000,
            durationMs: session.durationMs,
          });
          await writeHistory(core, session, {
            sceneId: session.sceneId,
            plays: 0,
            watchedSeconds: session.maxPosition,
            durationMs: session.durationMs,
            title: session.title,
          });
        }
        await recordActivity(core, session, 'stopped', position);
        if (!(await revokeCoreSession(core, session.coreSessionId))) session.lastFailure = 'revoke';
        warnPersist('stop', session);
        ownerCores.delete(sid);
        session.stopped = {
          stop_id: body.stop_id.toLowerCase(),
          at: now(),
          accepted: accepted ?? null,
        };
        await sessions.save(session);
        return void res.json({
          outcome: 'stopped',
          stop_id: session.stopped.stop_id,
          ...(accepted ? { accepted } : {}),
        });
      });
    })
  );

  router.post(
    '/api/v2/playback/:sid/replan',
    rateLimiter,
    requireSiloUser,
    large,
    handle('replan', async (req, res) => {
      const body = req.body && typeof req.body === 'object' ? req.body : {};
      res.set('Cache-Control', 'no-store');
      if (
        typeof body.installation_id === 'string' &&
        body.installation_id &&
        body.installation_id !== installationId
      ) {
        return void installationChanged(res);
      }
      const sid = req.params.sid;
      if (!isSessionId(sid)) return void sendProblem(res, 404, 'not_found');
      await sessions.withLock(sid, async () => {
        const session = await ownedSession(req, sid);
        if (!session || sessionEnded(session, now())) {
          return void sendProblem(res, 404, 'not_found', 'This playback session is not active.');
        }
        const position = nonNegative(body.position_seconds)
          ? body.position_seconds
          : (session.last?.position ?? session.startPosition);
        const plan = planFor(session, position);
        const attempted = Array.isArray(body.attempted_plan_keys) ? body.attempted_plan_keys : [];
        const failedHere =
          attempted.includes(plan.plan_attempt_key) ||
          body.plan_attempt_key === plan.plan_attempt_key;
        const failed = body.failure != null && failedHere;
        const isHls = session.delivery === 'hls';
        // A new HLS package: after the original failed on this device; after a failed package (Core ends a
        // stalled transcode with playback_restart_required), a bounded number of times; or for a seek before the
        // point a transcode started from (the playlist has only gaps there).
        const newPackage = failed
          ? isHls
            ? (session.hlsRestarts ?? 0) < MAX_HLS_RESTARTS
            : Boolean(session.hlsCapabilities)
          : isHls &&
            nonNegative(body.position_seconds) &&
            position * 1000 < (session.hls?.startPositionMs ?? 0) - SEEK_SLACK_MS;
        if (!failed && !newPackage) {
          // Seeks, track and quality changes: the same route, starting at the asked position.
          return void res.json(playableDecision(session.id, plan));
        }
        if (newPackage) {
          const core = req.siloUser.core;
          const hls = await createCoreHlsSession(
            core,
            session.sceneId,
            session.renditionId,
            position * 1000,
            session.hlsCapabilities ?? hlsPlayerCapabilities()
          );
          if (hls) {
            await recordActivity(core, session, 'stopped', position);
            await revokeCoreSession(core, session.coreSessionId);
            Object.assign(session, {
              delivery: 'hls',
              hls,
              hlsRestarts: (session.hlsRestarts ?? 0) + (failed && isHls ? 1 : 0),
              coreSessionId: hls.sessionId,
              coreActivity: { sequence: 0, kind: '' },
            });
            await recordActivity(core, session, 'started', position);
            warnPersist('replan', session);
            await sessions.save(session);
            rememberCore(sid, core);
            return void res.json(playableDecision(session.id, planFor(session, position)));
          }
          if (!failed) return void res.json(playableDecision(session.id, plan));
        }
        // No other route: say so instead of handing the same plan back in a loop.
        return void res.json(
          terminalDecision(
            session.id,
            'no_compatible_route',
            session.delivery === 'hls'
              ? 'This device could not play the converted version of this file.'
              : "This device could not play the file's original format, and Velvet has no other version for it.",
            false
          )
        );
      });
    })
  );

  // ---- offline progress ----

  router.post(
    '/api/v2/sync/progress',
    rateLimiter,
    requireSiloUser,
    large,
    handle('sync progress', async (req, res) => {
      const items = Array.isArray(req.body?.items) ? req.body.items : null;
      res.set('Cache-Control', 'no-store');
      if (!items || items.length < 1 || items.length > 100) {
        return void sendProblem(res, 422, 'validation_failed', 'items must hold 1 to 100 writes.');
      }
      const core = req.siloUser.core;
      const state = { generations: null };
      const results = [];
      let succeeded = 0;
      for (const [index, item] of items.entries()) {
        const mediaItemId =
          typeof item?.media_item_id === 'string'
            ? item.media_item_id
            : String(item?.media_item_id ?? '');
        const result = {
          index,
          ...(typeof item?.client_ref === 'string' ? { client_ref: item.client_ref } : {}),
        };
        let outcome = 'failed';
        let missing = false;
        try {
          let sceneId = contentIds.parse(mediaItemId)?.sceneId ?? '';
          let renditionId = null;
          if (!sceneId && DECIMAL.test(mediaItemId)) {
            const file = await files.resolve(mediaItemId);
            sceneId = file?.sceneId ?? '';
            renditionId = file?.renditionId ?? null;
          }
          if (!sceneId || !nonNegative(item?.position_ms)) {
            missing = true;
          } else {
            const scene = await loadSceneRendition(core, sceneId, renditionId);
            const durationMs = item.duration_ms > 0 ? item.duration_ms : scene.rendition.durationMs;
            outcome = await writeResume(core, state, {
              libraryId: scene.libraryId,
              sceneId,
              positionMs: Math.min(item.position_ms, durationMs || item.position_ms),
              durationMs,
            });
          }
        } catch (error) {
          missing = error instanceof CoreRequestError && error.status === 404;
        }
        if (outcome === 'saved' || outcome === 'dropped') {
          succeeded += 1;
          results.push({ ...result, media_item_id: mediaItemId, status: 'success' });
        } else {
          const status = missing ? 404 : 500;
          results.push({
            ...result,
            media_item_id: mediaItemId,
            status: 'failure',
            failure: {
              type: `https://siloserver.org/problems/${missing ? 'not_found' : 'internal_error'}`,
              title: missing ? 'Not Found' : 'Internal Server Error',
              status,
              detail: missing ? 'Catalog item not found.' : 'Progress could not be updated.',
            },
          });
        }
      }
      warnPersist('sync progress', state);
      return void res.json({
        items: results,
        summary: { total: items.length, succeeded, failed: items.length - succeeded },
      });
    })
  );
}
