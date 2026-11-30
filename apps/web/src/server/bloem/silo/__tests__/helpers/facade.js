import crypto from 'node:crypto';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { vi } from 'vitest';

import { createCoreClient } from '../../core.js';
import { createSiloFacadeRouter } from '../../router.js';
import { createSiloTokenStore } from '../../tokenStore.js';
import { fakeClock, fakeStore } from './memoryStore.js';

// Shared harness for the Silo façade's Core-backed routes (sessions, history, posters): the
// façade router on a real HTTP server, a signed-in admin, and a fake Velvet Core behind fetch.

const fixture = (name) =>
  JSON.parse(readFileSync(new URL(`../fixtures/${name}`, import.meta.url), 'utf8'));

export const LIVE_FIXTURE = fixture('velvet-live.json');
export const HISTORY_FIXTURE = fixture('velvet-history.json');
export const CORE = 'http://core.test';
export const SERVICE_TOKEN = `gateway-service-token-${'s'.repeat(40)}`;
export const PUBLIC_URL = 'https://velvet.example.test';
export const ISSUER = 'https://auth.example.test/application/o/velvet/';
export const POSTER_KEY = crypto.randomBytes(32).toString('base64');
export const ENV = Object.freeze({
  BLOEM_SILO_TOKEN_KEY: crypto.randomBytes(32).toString('base64'),
  BLOEM_SILO_POSTER_KEY: POSTER_KEY,
  BLOEM_SILO_SERVER_ID: '3f2a9d5e-6b1c-4c7e-9a0d-2f4b8c1e7a35',
});
export const LIVE_PATH = '/api/v1/bloem/admin/activity/live';
export const HISTORY_PATH = '/api/v1/bloem/admin/activity/history';
export const ADA = LIVE_FIXTURE.items[0].accountDigest;
export const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;

// Values the façade must never log (tokens, emails, client addresses).
export const SECRET_VALUES = [SERVICE_TOKEN, 'ada@example.test', '203.0.113.7', '198.51.100.23'];

/** A cover's image bytes: a PNG signature and some filler. */
export const coverBytes = (seed, size = 2048) =>
  Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    Buffer.alloc(size - 8, seed),
  ]);

export const fakeOidc = () => ({
  authority: ISSUER,
  clientId: 'velvet',
  clientSecret: 'client-secret',
  discovery: vi.fn(),
  buildAuthorizationUrl: vi.fn(),
  authorizationCodeGrant: vi.fn(),
  refreshTokenGrant: vi.fn(),
  fetchUserInfo: vi.fn(),
  randomNonce: () => 'nonce',
});

/** Core's cursor: base64url of "<lastActivityAt>|<id>" (activity.encodeCursor). */
const coreCursor = (row) =>
  Buffer.from(`${row.lastActivityAt}|${row.id}`, 'utf8').toString('base64url');

const assetId = (sceneId) => `asset-${sceneId.slice(0, 8)}`;

/**
 * Velvet Core over a fake fetch: the play log (live list, stop, history with Core's paging) and
 * scene covers (artwork metadata, then the generated asset's content), with switchable failures.
 * `covers` maps a scene id to `{bytes, contentType, contentLength?}`, or to 'pending' (an
 * artwork row without a ready asset). A scene without an entry has no cover (Core 404).
 */
export function fakeCore({
  live = LIVE_FIXTURE.items,
  history = HISTORY_FIXTURE.items,
  covers = {},
} = {}) {
  const state = {
    live: live.map((item) => ({ ...item })),
    history: history.map((item) => ({ ...item })),
    covers: { ...covers },
    // 'throw' | 'hang' | a status number | 'html' | null
    failure: null,
    // Same failures, for the cover content request only.
    contentFailure: null,
    calls: [],
  };
  const fail = (failure, init) => {
    if (failure === 'throw') throw new TypeError('fetch failed: connect ECONNREFUSED');
    if (failure === 'hang') {
      return new Promise((resolve, reject) => {
        init.signal?.addEventListener('abort', () => reject(init.signal.reason));
      });
    }
    if (typeof failure === 'number') {
      return Response.json(
        { error: { code: 'internal_error', message: `token ${SERVICE_TOKEN}` } },
        { status: failure }
      );
    }
    if (failure === 'html') {
      return new Response('<html>bad gateway</html>', {
        status: 200,
        headers: { 'content-type': 'text/html' },
      });
    }
    return null;
  };
  const notFound = (code) => Response.json({ error: { code } }, { status: 404 });

  const fetchImpl = vi.fn(async (url, init = {}) => {
    const target = new URL(String(url));
    const method = init.method ?? 'GET';
    state.calls.push({
      method,
      path: target.pathname,
      search: target.search,
      query: Object.fromEntries(target.searchParams),
      headers: init.headers,
    });
    const content = /^\/api\/v1\/libraries\/([^/]+)\/generated-assets\/([^/]+)\/content$/.exec(
      target.pathname
    );
    if (state.failure) return fail(state.failure, init);
    if (content && state.contentFailure) return fail(state.contentFailure, init);

    if (method === 'GET' && target.pathname === LIVE_PATH) {
      return Response.json({ items: state.live });
    }
    if (method === 'DELETE' && target.pathname.startsWith(`${LIVE_PATH}/`)) {
      const id = decodeURIComponent(target.pathname.slice(LIVE_PATH.length + 1));
      const index = state.live.findIndex((item) => item.sessionId === id);
      if (index < 0) {
        return Response.json(
          { error: { code: 'playback_not_found', message: 'The playback session was not found.' } },
          { status: 404 }
        );
      }
      state.live.splice(index, 1);
      return new Response(null, { status: 204 });
    }
    if (method === 'GET' && target.pathname === HISTORY_PATH) {
      const query = target.searchParams;
      let rows = state.history;
      if (query.has('accountDigest')) {
        rows = rows.filter((row) => row.accountDigest === query.get('accountDigest'));
      }
      if (query.has('completed')) {
        rows = rows.filter((row) => String(row.completed) === query.get('completed'));
      }
      if (query.has('cursor')) {
        const index = rows.findIndex((row) => coreCursor(row) === query.get('cursor'));
        if (index < 0) {
          return Response.json({ error: { code: 'invalid_request' } }, { status: 400 });
        }
        rows = rows.slice(index + 1);
      }
      const limit = Number(query.get('limit') ?? 50);
      const items = rows.slice(0, limit);
      return Response.json({
        items,
        nextCursor: rows.length > limit ? coreCursor(items.at(-1)) : null,
      });
    }
    const artwork = /^\/api\/v1\/libraries\/([^/]+)\/artwork\/scene\/([^/]+)\/cover$/.exec(
      target.pathname
    );
    if (method === 'GET' && artwork) {
      const [, libraryId, sceneId] = artwork.map(decodeURIComponent);
      const cover = state.covers[sceneId];
      if (!cover) return notFound('artwork_not_found');
      const ready = cover !== 'pending';
      return Response.json({
        libraryId,
        targetKind: 'scene',
        targetId: sceneId,
        role: 'cover',
        assetId: assetId(sceneId),
        recipeVersion: 'provider-scene-cover-v1',
        status: ready ? 'ready' : 'pending',
        url: ready
          ? `/api/v1/libraries/${libraryId}/generated-assets/${assetId(sceneId)}/content`
          : '',
        createdAt: '2026-11-30T09:00:00Z',
        updatedAt: '2026-11-30T09:00:00Z',
      });
    }
    if (method === 'GET' && content) {
      const entry = Object.entries(state.covers).find(
        ([sceneId, cover]) => cover !== 'pending' && assetId(sceneId) === content[2]
      );
      if (!entry) return notFound('asset_not_found');
      const cover = entry[1];
      return new Response(cover.bytes, {
        status: 200,
        headers: {
          'content-type': cover.contentType,
          'content-length': String(cover.contentLength ?? cover.bytes.length),
          etag: '"core-etag"',
          'cache-control': 'private, max-age=300',
          'content-disposition': 'inline; filename="cover.png"',
          'set-cookie': 'core=1',
          'x-core-internal': 'yes',
        },
      });
    }
    return notFound('not_found');
  });
  return { state, fetchImpl };
}

const servers = [];

/** Closes every server startFacade opened; call from afterEach. */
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

/**
 * The façade on a fresh HTTP server, with a signed-in admin. `fake` options go to fakeCore,
 * `coreOptions` to createCoreClient; anything else overrides createSiloFacadeRouter's options.
 */
export async function startFacade({ fake, coreOptions = {}, ...overrides } = {}) {
  const clock = fakeClock();
  const store = fakeStore(clock);
  const core = fakeCore(fake);
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const limited = [];
  const app = express();
  app.use(
    createSiloFacadeRouter({
      env: ENV,
      store,
      oidc: fakeOidc(),
      logger,
      rateLimiter: (req, res, next) => {
        limited.push(`${req.method} ${req.path}`);
        next();
      },
      publicUrl: PUBLIC_URL,
      core: createCoreClient({
        baseUrl: `${CORE}/`,
        serviceToken: SERVICE_TOKEN,
        fetchImpl: core.fetchImpl,
        ...coreOptions,
      }),
      now: clock.now,
      ...overrides,
    })
  );
  app.use((req, res) => res.status(299).type('text/plain').send('velvet'));
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();

  const request = (method, path, { headers = {}, body } = {}) =>
    new Promise((resolve, reject) => {
      const payload =
        body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
      const req = http.request(
        {
          host: '127.0.0.1',
          port,
          method,
          path,
          // One connection per request: a 401 that leaves a body unread closes its socket.
          agent: false,
          headers: {
            ...(payload === undefined ? {} : { 'content-type': 'application/json' }),
            ...headers,
          },
        },
        (res) => {
          const chunks = [];
          res.on('data', (chunk) => chunks.push(chunk));
          res.on('error', reject);
          res.on('end', () => {
            const raw = Buffer.concat(chunks);
            const text = raw.toString('utf8');
            let json;
            try {
              json = JSON.parse(text);
            } catch {
              json = undefined;
            }
            resolve({
              status: res.statusCode,
              headers: res.headers,
              raw,
              text,
              json,
              complete: res.complete,
            });
          });
        }
      );
      req.on('error', reject);
      if (payload !== undefined) req.write(payload);
      req.end();
    });

  const tokens = createSiloTokenStore({
    store,
    tokenKey: ENV.BLOEM_SILO_TOKEN_KEY,
    now: clock.now,
  });
  const issued = await tokens.issueTokens(
    {
      subject: 'ak-sub-1',
      issuer: ISSUER,
      accountDigest: ADA,
      displayName: 'Ada Admin',
      email: 'ada@example.test',
      username: 'ada',
    },
    'ak-refresh-1'
  );
  const auth = { authorization: `Bearer ${issued.accessToken}` };
  const as = (method, path, options = {}) =>
    request(method, path, { ...options, headers: { ...auth, ...options.headers } });
  return { request, as, auth, clock, core, logger, limited };
}

/** Everything the façade logged, as one string. */
export const logged = (logger) =>
  JSON.stringify(
    Object.values(logger).flatMap((fn) =>
      typeof fn === 'function' && fn.mock ? fn.mock.calls : []
    )
  );

export const jsonType = (value) =>
  value === null ? 'null' : Array.isArray(value) ? 'array' : typeof value;

/** The token part of a façade poster path. */
export const posterToken = (url) => url.slice('/api/bloem/silo/poster/'.length);
