// @vitest-environment node
import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { createApiRateLimiter } from '../api-admission.js';
import { createBrowserGatewayRoutes } from '../velvet-gateway-routes.js';
import { createVelvetServerGateway } from '../velvet-server-gateway.js';
import { isCacheableCatalogRead } from '../velvet-api-cache.js';

const servers = [];
afterEach(async () => {
  vi.restoreAllMocks();
  await Promise.all(servers.splice(0).map((server) => new Promise((done) => server.close(done))));
});

const memoryStore = () => {
  const values = new Map();
  return {
    get: async (key) => values.get(key) ?? null,
    set: async (key, value) => {
      values.set(key, value);
      return true;
    },
    incr: async (key) => {
      const next = Number(values.get(key) ?? 0) + 1;
      values.set(key, next);
      return next;
    },
  };
};

// Core's entity directory: every answer carries an ETag and private, no-cache, and
// an If-None-Match naming the current ETag is answered 304 with no body.
const startGateway = async () => {
  let etag = '"7-aaaa"';
  const seen = [];
  const upstream = vi.fn(async (request) => {
    seen.push({ url: request.url, ifNoneMatch: request.headers.get('if-none-match') });
    const headers = { ETag: etag, 'Cache-Control': 'private, no-cache' };
    if (request.headers.get('if-none-match') === etag)
      return new Response(null, { status: 304, headers });
    return Response.json({ items: [{ id: 'p1', name: 'Ada' }], total: 1 }, { headers });
  });
  const app = express();
  app.use((req, _res, next) => {
    req.session = { user: { id: 'viewer', roles: ['user'] }, tokens: { access_token: 'v' } };
    next();
  });
  app.use(
    createBrowserGatewayRoutes({
      requireAuth: (_req, _res, next) => next(),
      requireAdmin: (_req, _res, next) => next(),
      admission: createApiRateLimiter(),
      gateway: createVelvetServerGateway({
        origin: 'http://server.invalid',
        fetchImpl: upstream,
        cacheStore: memoryStore(),
      }),
    })
  );
  const server = app.listen(0, '127.0.0.1');
  servers.push(server);
  await new Promise((resolve) => server.once('listening', resolve));
  const base = `http://127.0.0.1:${server.address().port}`;
  return {
    upstream,
    seen,
    setEtag: (value) => {
      etag = value;
    },
    read: (path, headers = {}) => fetch(base + path, { headers }),
  };
};

const paths = [
  '/api/v1/libraries/library-1/entity-directory?kind=performer',
  '/api/v1/libraries/library-1/entity-directory?kind=performer&sort=created_at&direction=desc&limit=100',
  '/api/v1/libraries/library-1/entity-directory/summary?kind=performer&limit=100&sort=created_at&direction=desc',
  '/api/v1/libraries/library-1/entity-directory/summary?kind=studio&q=ada&limit=12',
];

describe('entity directory through the Web gateway', () => {
  it('passes Core’s ETag and Cache-Control through and answers a matching If-None-Match with 304', async () => {
    const gateway = await startGateway();
    for (const path of paths) {
      const first = await gateway.read(path);
      expect(first.status, path).toBe(200);
      expect(first.headers.get('etag'), path).toBe('"7-aaaa"');
      expect(first.headers.get('cache-control'), path).toBe('private, no-cache');
      expect((await first.json()).items[0].name).toBe('Ada');

      const again = await gateway.read(path, { 'If-None-Match': '"7-aaaa"' });
      expect(again.status, path).toBe(304);
      expect(again.headers.get('etag'), path).toBe('"7-aaaa"');
      expect(await again.text(), path).toBe('');
      expect(gateway.seen.at(-1).ifNoneMatch, path).toBe('"7-aaaa"');
    }
  });

  it('never answers a directory read from the gateway cache, so a Core-side write shows at once', async () => {
    const gateway = await startGateway();
    for (const path of paths) {
      expect(isCacheableCatalogRead({ method: 'GET', originalUrl: path }), path).toBe(false);
      const calls = gateway.upstream.mock.calls.length;
      await (await gateway.read(path)).text();
      // A scan or job changed the catalog in Core; nothing passed through the gateway.
      gateway.setEtag('"8-bbbb"');
      const after = await gateway.read(path, { 'If-None-Match': '"7-aaaa"' });
      expect(after.status, path).toBe(200);
      expect(after.headers.get('etag'), path).toBe('"8-bbbb"');
      expect(gateway.upstream.mock.calls.length - calls, path).toBe(2);
      gateway.setEtag('"7-aaaa"');
    }
  });

  it('forwards If-None-Match only for routes that revalidate', async () => {
    const gateway = await startGateway();
    await (
      await gateway.read('/api/v1/libraries/library-1/entities?kind=tag', {
        'If-None-Match': '"x"',
      })
    ).text();
    expect(gateway.seen.at(-1).ifNoneMatch).toBeNull();
  });
});
