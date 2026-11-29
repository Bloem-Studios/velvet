// @vitest-environment node
import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { createApiRateLimiter } from '../api-admission.js';
import { createBrowserGatewayRoutes } from '../velvet-gateway-routes.js';
import { createVelvetServerGateway } from '../velvet-server-gateway.js';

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

const etag = `"${'a'.repeat(64)}"`;
const path = '/api/v1/scenes/scene-1/clip-thumbnails/83251';

// Core's clip thumbnail: the JPEG with its ETag, 304 for a matching If-None-Match,
// and asset_generating with Retry-After and no-store while it is being made.
const startGateway = async () => {
  let ready = true;
  const seen = [];
  const upstream = vi.fn(async (request) => {
    seen.push({ url: request.url, ifNoneMatch: request.headers.get('if-none-match') });
    if (!ready) {
      return Response.json(
        { error: { code: 'asset_generating', message: 'The clip thumbnail is being made.' } },
        { status: 404, headers: { 'Retry-After': '2', 'Cache-Control': 'no-store' } }
      );
    }
    const headers = { ETag: etag, 'Cache-Control': 'private, max-age=300' };
    if (request.headers.get('if-none-match') === etag) {
      return new Response(null, { status: 304, headers });
    }
    return new Response(new Uint8Array([0xff, 0xd8, 0xff, 0xd9]), {
      headers: { ...headers, 'Content-Type': 'image/jpeg' },
    });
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
    seen,
    setReady: (value) => {
      ready = value;
    },
    read: (target, headers = {}) => fetch(base + target, { headers }),
  };
};

describe('clip thumbnails through the Web gateway', () => {
  it('passes the frame and its ETag through, forwards If-None-Match and passes a 304 through', async () => {
    const gateway = await startGateway();
    const first = await gateway.read(path);
    expect(first.status).toBe(200);
    expect(first.headers.get('etag')).toBe(etag);
    expect(first.headers.get('cache-control')).toBe('private, max-age=300');
    expect(first.headers.get('content-type')).toBe('image/jpeg');
    expect(new Uint8Array(await first.arrayBuffer())).toEqual(
      new Uint8Array([0xff, 0xd8, 0xff, 0xd9])
    );
    expect(gateway.seen.at(-1).url).toBe(`http://server.invalid${path}`);

    const again = await gateway.read(path, { 'If-None-Match': etag });
    expect(gateway.seen.at(-1).ifNoneMatch).toBe(etag);
    expect(again.status).toBe(304);
    expect(again.headers.get('etag')).toBe(etag);
    expect(await again.text()).toBe('');
  });

  it('passes the not-ready answer through with its Retry-After, never stored', async () => {
    const gateway = await startGateway();
    gateway.setReady(false);
    const generating = await gateway.read(path);
    expect(generating.status).toBe(404);
    expect(generating.headers.get('retry-after')).toBe('2');
    expect(generating.headers.get('cache-control')).toBe('no-store');
    expect((await generating.json()).error.code).toBe('asset_generating');

    gateway.setReady(true);
    const ready = await gateway.read(path);
    expect(ready.status).toBe(200);
    expect(gateway.seen).toHaveLength(2);
  });
});
