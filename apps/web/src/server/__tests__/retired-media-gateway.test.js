// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { mountRetiredMediaGateway } from '../retired-media-gateway.js';

describe('retired media gateway', () => {
  let server;
  let origin;

  beforeAll(async () => {
    const app = express();
    mountRetiredMediaGateway(app);
    // Stands in for the SPA fallback that the gateway mounts after it.
    app.get('/{*splat}', (_req, res) => res.type('html').send('<!doctype html>'));
    server = http.createServer(app);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  });

  afterAll(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  it.each(['/media/', '/media/scene/1/stream', '/media/x/'])(
    'fails closed with JSON for %s',
    async (path) => {
      for (const method of ['GET', 'POST']) {
        const response = await fetch(`${origin}${path}`, { method });
        expect(response.status).toBe(404);
        expect(await response.json()).toEqual({
          error: 'Not found',
          message: 'Legacy media routes are retired.',
        });
      }
    }
  );

  it('leaves /media without a slash to the routes after it, as Express 4 did', async () => {
    const response = await fetch(`${origin}/media`);
    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toContain('text/html');
  });
});
