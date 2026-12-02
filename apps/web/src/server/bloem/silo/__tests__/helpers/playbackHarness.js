import crypto from 'node:crypto';
import http from 'node:http';
import { once } from 'node:events';

import express, { Router } from 'express';
import { vi } from 'vitest';

import { createFileIndex } from '../../fileIndex.js';
import { createIdMap } from '../../ids.js';
import { registerPlaybackRoutes } from '../../playback.js';
import { sendProblem } from '../../problem.js';
import { createUserCoreClient } from '../../userCore.js';
import { fakeClock, fakeStore } from './memoryStore.js';

// Harness for the Silo playback routes (playback.js): the routes on a real HTTP server, a fake requireSiloUser
// (bearer "user-ada" / "user-bob"), and a fake Velvet Core behind fetch serving a scene, its original media with
// Range, playback plans and sessions, resume, history and clear generations.

export const CORE = 'http://core.test';
export const PROTOCOL_TOKEN = `protocol-service-token-${'p'.repeat(32)}`;
export const SERVER_ID = '3f2a9d5e-6b1c-4c7e-9a0d-2f4b8c1e7a35';
export const LIBRARY = '11111111-2222-4333-8444-555555555555';
export const SCENE = 'aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee';
export const RENDITION = 'cccccccc-dddd-4eee-8fff-000000000001';
export const ORPHAN_RENDITION = 'cccccccc-dddd-4eee-8fff-000000000002';
export const CORE_SESSION = '99999999-8888-4777-8666-555555555555';
// Core HLS sessions: the first package, then the ones that replace it.
export const HLS_SESSIONS = [
  '77777777-6666-4555-8444-333333333331',
  '77777777-6666-4555-8444-333333333332',
  '77777777-6666-4555-8444-333333333333',
];
export const SEGMENT = Buffer.from('fmp4-segment-bytes');
const coreSessions = new Set([CORE_SESSION, ...HLS_SESSIONS]);
const resource = (sid, id) => `/api/v1/playback-sessions/${sid}/resources/${id}`;
export const masterPlaylist = (sid) =>
  `#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1200000\n${resource(sid, 'MediaPl4yl1st')}\n` +
  `#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=280268,CODECS="avc1.64001f",RESOLUTION=720x480,URI="${resource(sid, 'Ifr4me')}"\n`;
export const mediaPlaylist = (sid) =>
  `#EXTM3U\n#EXT-X-MAP:URI="${resource(sid, 'In1t_seg')}"\n#EXTINF:4.000,\n${resource(sid, 'Seg-0001')}\n#EXT-X-ENDLIST\n`;
export const MEDIA = Buffer.from(Array.from({ length: 256 * 1024 }, (_, index) => index % 251));
export const ETAG = '"0123abcd"';
export const DURATION_MS = 600_000;
export const CREDENTIALS = {
  'user-ada': {
    identity: { accountDigest: 'a'.repeat(64), subject: 'ada' },
    credential: { username: 'ada', code: 'ADA-CODE-1234' },
  },
  'user-bob': {
    identity: { accountDigest: 'b'.repeat(64), subject: 'bob' },
    credential: { username: 'bob', code: 'BOB-CODE-5678' },
  },
};
export const SECRET_VALUES = ['ADA-CODE-1234', 'BOB-CODE-5678', PROTOCOL_TOKEN, '127.0.0.1'];

export const sceneDocument = (container = 'mov,mp4,m4a,3gp,3g2,mj2') => ({
  id: SCENE,
  library: { id: LIBRARY, name: 'Scenes' },
  title: 'A Scene',
  editions: [
    {
      id: 'e1',
      presentations: [
        {
          id: 'p1',
          renditions: [
            {
              id: RENDITION,
              container,
              videoCodec: 'h264',
              audioCodec: 'aac',
              hdrFormat: '',
              width: 1920,
              height: 1080,
              bitrate: 8_000_000,
              durationMs: DURATION_MS,
            },
          ],
        },
      ],
    },
  ],
});

/** A Range answer for MEDIA (one range, as Go's ServeContent). */
function mediaResponse(method, headers) {
  const range = headers.range ?? headers.Range;
  const base = {
    'content-type': 'video/mp4',
    'accept-ranges': 'bytes',
    etag: ETAG,
    'last-modified': 'Mon, 30 Nov 2026 09:00:00 GMT',
    'cache-control': 'private, no-store',
    'set-cookie': 'core=1',
  };
  if (headers['if-none-match'] === ETAG)
    return new Response(null, { status: 304, headers: { etag: ETAG } });
  if (range) {
    const match = /^bytes=(\d+)-(\d*)$/.exec(range);
    const start = Number(match?.[1]);
    const end = match?.[2] ? Math.min(Number(match[2]), MEDIA.length - 1) : MEDIA.length - 1;
    if (!match || start >= MEDIA.length || end < start) {
      return new Response(null, {
        status: 416,
        headers: { 'content-range': `bytes */${MEDIA.length}` },
      });
    }
    const slice = MEDIA.subarray(start, end + 1);
    return new Response(method === 'HEAD' ? null : slice, {
      status: 206,
      headers: {
        ...base,
        'content-length': String(slice.length),
        'content-range': `bytes ${start}-${end}/${MEDIA.length}`,
      },
    });
  }
  return new Response(method === 'HEAD' ? null : MEDIA, {
    status: 200,
    headers: { ...base, 'content-length': String(MEDIA.length) },
  });
}

export function fakeCore() {
  const state = {
    calls: [],
    scene: sceneDocument(),
    media: 'ok', // 'ok' | 'deny' | 'slow'
    planStatus: 200,
    hlsIntent: 'transcode', // what Core plans for HLS-only capabilities: 'transcode' | 'remux' | 'none'
    hlsSessions: 0,
    resumeMs: 120_000,
    generations: { resume: 3, history: 5 },
    resume: null, // the last written resume { positionMs, durationMs } | 'deleted'
    resumeWrites: [],
    history: [],
    activity: [],
    revoked: [],
    slowCancelled: false,
  };
  const json = (body, status = 200) => Response.json(body, { status });
  const problem = (status, code, extra = {}) => json({ error: { code, ...extra } }, status);

  const fetchImpl = vi.fn(async (url, init = {}) => {
    const target = new URL(String(url));
    const method = init.method ?? 'GET';
    const headers = init.headers ?? {};
    const body = init.body ? JSON.parse(init.body) : undefined;
    state.calls.push({
      method,
      path: target.pathname,
      query: Object.fromEntries(target.searchParams),
      headers,
      body,
    });
    const path = target.pathname;
    const generation = () => Number(target.searchParams.get('clearGeneration'));
    const erased = (category) =>
      problem(409, 'user_data_erased', {
        details: { category, clearGenerations: state.generations },
      });

    if (method === 'GET' && path === `/api/v1/scenes/${SCENE}`) return json(state.scene);
    if (path.startsWith('/api/v1/scenes/') && path.endsWith('/media')) {
      if (path !== `/api/v1/scenes/${SCENE}/renditions/${RENDITION}/media`)
        return problem(404, 'media_not_found');
      if (state.media === 'deny') {
        return method === 'HEAD'
          ? new Response(null, { status: 403 })
          : problem(403, 'original_media_denied_by_policy');
      }
      if (state.media === 'slow' && method === 'GET') {
        let timer;
        const stream = new ReadableStream({
          start(controller) {
            controller.enqueue(new Uint8Array(64 * 1024));
            timer = setInterval(() => controller.enqueue(new Uint8Array(64 * 1024)), 20);
          },
          cancel() {
            clearInterval(timer);
            state.slowCancelled = true;
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'content-type': 'video/mp4', 'accept-ranges': 'bytes' },
        });
      }
      return mediaResponse(method, headers);
    }
    if (method === 'POST' && path === `/api/v1/scenes/${SCENE}/playback-plans`) {
      if (state.planStatus !== 200) return problem(state.planStatus, 'playback_denied_by_policy');
      if (body.capabilities?.containers?.includes('hls')) {
        if (state.hlsIntent === 'none') return problem(409, 'no_compatible_rendition');
        const sessionId = HLS_SESSIONS[state.hlsSessions];
        state.hlsSessions += 1;
        const transcode = state.hlsIntent === 'transcode';
        return json({
          sessionId,
          intent: state.hlsIntent,
          masterManifestUrl: `/api/v1/playback-sessions/${sessionId}/master.m3u8`,
          startPositionMs: body.startPositionMs ?? 0,
          rendition: { id: RENDITION, width: 1920, height: 1080 },
          streamPlan: {
            video: {
              action: transcode ? 'transcode' : 'copy',
              sourceCodec: 'mpeg4',
              outputCodec: transcode ? 'h264' : 'mpeg4',
            },
            audio: {
              action: transcode ? 'transcode' : 'copy',
              sourceCodec: 'mp3',
              outputCodec: transcode ? 'aac' : 'mp3',
            },
          },
        });
      }
      return json({
        sessionId: CORE_SESSION,
        intent: 'direct',
        masterManifestUrl: '/x',
        startPositionMs: body.startPositionMs ?? 0,
      });
    }
    const sessionPath = /^\/api\/v1\/playback-sessions\/([^/]+)(\/.*)?$/.exec(path);
    if (sessionPath && coreSessions.has(sessionPath[1])) {
      const [, sid, rest = ''] = sessionPath;
      if (method === 'POST' && rest === '/activity') {
        state.activity.push({ ...body, session: sid });
        return json({ ...body });
      }
      if (method === 'DELETE' && rest === '') {
        state.revoked.push(sid);
        return new Response(null, { status: 204 });
      }
      const playlist = (text) =>
        new Response(method === 'HEAD' ? null : text, {
          headers: { 'content-type': 'application/vnd.apple.mpegurl' },
        });
      if (rest === '/master.m3u8') return playlist(masterPlaylist(sid));
      if (rest === '/resources/MediaPl4yl1st') return playlist(mediaPlaylist(sid));
      if (rest === '/resources/Seg-0001' || rest === '/resources/In1t_seg') {
        return new Response(method === 'HEAD' ? null : SEGMENT, {
          headers: {
            'content-type': 'video/iso.segment',
            'content-length': String(SEGMENT.length),
          },
        });
      }
      if (rest.startsWith('/resources/')) return problem(404, 'playback_resource_not_found');
    }
    if (method === 'GET' && path === '/api/v1/user-data')
      return json({ clearGenerations: state.generations });
    const resumePath = `/api/v1/libraries/${LIBRARY}/scenes/${SCENE}/resume`;
    if (path === resumePath) {
      if (method === 'GET') {
        return state.resumeMs
          ? json({ positionMs: state.resumeMs, durationMs: DURATION_MS })
          : problem(404, 'resume_not_found');
      }
      if (!target.searchParams.has('clearGeneration'))
        return problem(428, 'clear_generation_required');
      if (generation() !== state.generations.resume) return erased('resume');
      state.resume = method === 'DELETE' ? 'deleted' : body;
      state.resumeWrites.push(state.resume);
      return new Response(null, { status: 204 });
    }
    if (method === 'PUT' && path === `/api/v1/history/${SCENE}`) {
      if (generation() !== state.generations.history) return erased('history');
      state.history.push(body);
      return new Response(null, { status: 204 });
    }
    return problem(404, 'not_found');
  });
  return { state, fetchImpl };
}

const servers = [];

export async function closeServers() {
  await Promise.all(
    servers.splice(0).map(
      (server) =>
        new Promise((resolve) => {
          server.closeAllConnections();
          server.close(resolve);
        })
    )
  );
}

/** The playback routes on a fresh server; `fileId` is a playable file, `orphanFileId` one without a scene. */
export async function startPlayback() {
  const clock = fakeClock();
  const store = fakeStore(clock);
  let counter = 0;
  store.incr = async () => (counter += 1);
  const ids = createIdMap({ store });
  const files = createFileIndex({ store, ids });
  const fileId = await files.fileIdFor({
    renditionId: RENDITION,
    sceneId: SCENE,
    libraryId: LIBRARY,
  });
  const orphanFileId = await ids.toDecimal('file', ORPHAN_RENDITION);
  const core = fakeCore();
  const userCore = createUserCoreClient({
    baseUrl: CORE,
    protocolServiceToken: PROTOCOL_TOKEN,
    fetchImpl: core.fetchImpl,
  });
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const requireSiloUser = (req, res, next) => {
    const match = /^Bearer (.+)$/.exec(req.headers.authorization || '');
    const user = match && CREDENTIALS[match[1]];
    if (!user) return sendProblem(res, 401, 'authentication_required');
    req.siloUser = { ...user, core: userCore.forCredential(user.credential, { source: req.ip }) };
    return next();
  };
  const tokenKey = crypto.randomBytes(32).toString('base64');
  let port;
  /** A fresh router instance over the same store (a gateway restart); requests go to it from now on. */
  const listen = async () => {
    const router = Router();
    registerPlaybackRoutes(router, {
      requireSiloUser,
      store,
      ids,
      userCore,
      tokenKey,
      serverId: SERVER_ID,
      logger,
      now: clock.now,
    });
    const app = express();
    app.use(router);
    const server = http.createServer(app);
    servers.push(server);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    port = server.address().port;
  };
  await listen();

  const request = (method, path, { headers = {}, body, user = 'user-ada' } = {}) =>
    new Promise((resolve, reject) => {
      const payload =
        body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
      const req = http.request(
        {
          host: '127.0.0.1',
          port,
          method,
          path,
          agent: false,
          headers: {
            ...(user ? { authorization: `Bearer ${user}` } : {}),
            ...(payload === undefined
              ? {}
              : {
                  'content-type': 'application/json',
                  'content-length': Buffer.byteLength(payload),
                }),
            ...headers,
          },
        },
        (res) => {
          const chunks = [];
          res.on('data', (chunk) => chunks.push(chunk));
          res.on('error', reject);
          res.on('end', () => {
            const raw = Buffer.concat(chunks);
            let json;
            try {
              json = JSON.parse(raw.toString('utf8'));
            } catch {
              json = undefined;
            }
            resolve({ status: res.statusCode, headers: res.headers, raw, json });
          });
        }
      );
      req.on('error', reject);
      if (payload !== undefined) req.write(payload);
      req.end();
    });

  /** Opens a media GET, reads its first bytes, then hangs up. */
  const readAndHangUp = (path, { user = 'user-ada' } = {}) =>
    new Promise((resolve, reject) => {
      const req = http.request(
        {
          host: '127.0.0.1',
          port,
          method: 'GET',
          path,
          agent: false,
          headers: { authorization: `Bearer ${user}` },
        },
        (res) => {
          res.once('data', () => {
            req.destroy();
            resolve(res.statusCode);
          });
        }
      );
      req.on('error', (error) => (error.code === 'ECONNRESET' ? undefined : reject(error)));
      req.end();
    });

  const startBody = (overrides = {}) => ({
    installation_id: SERVER_ID,
    protocol_version: 3,
    client_features: ['header_authenticated_media_v1'],
    file_id: fileId,
    profile_id: '1',
    playback_attempt_id: crypto.randomUUID(),
    quality_preference: 'auto',
    subtitle_fidelity_preference: 'allow_simplified',
    metered: false,
    client_capabilities: {},
    client_playback_context: { protocol_version: 3, form_factor: 'phone' },
    ...overrides,
  });

  return {
    request,
    readAndHangUp,
    startBody,
    restart: listen,
    clock,
    core,
    logger,
    fileId,
    orphanFileId,
    store,
  };
}

export const logged = (logger) =>
  JSON.stringify(
    Object.values(logger).flatMap((fn) =>
      typeof fn === 'function' && fn.mock ? fn.mock.calls : []
    )
  );
