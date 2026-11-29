// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { DEVICE_TOKENS_REPLACED, createDeviceTokenRouter } from '../device-token-routes.js';

describe('retired device-token routes', () => {
  let server;
  let origin;

  beforeAll(async () => {
    const app = express();
    app.use(createDeviceTokenRouter());
    app.use((_req, res) => res.status(404).send('<html>spa</html>'));
    server = http.createServer(app);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  });

  afterAll(
    () =>
      new Promise((resolve) => {
        server.closeAllConnections();
        server.close(resolve);
      })
  );

  it.each([
    ['GET', '/api/device-tokens'],
    ['POST', '/api/device-tokens'],
    ['POST', '/api/device-tokens/deovr'],
    ['DELETE', '/api/device-tokens/token-1'],
  ])('%s %s tells the caller to pair again', async (method, path) => {
    const response = await fetch(`${origin}${path}`, {
      method,
      headers: { 'Content-Type': 'application/json' },
      body: method === 'GET' ? undefined : JSON.stringify({ deviceName: 'TV' }),
      signal: AbortSignal.timeout(2000),
    });
    expect(response.status).toBe(410);
    expect(response.headers.get('cache-control')).toBe('no-store');
    const body = await response.json();
    expect(body).toEqual(DEVICE_TOKENS_REPLACED);
    expect(body.error).toMatch(/Settings → Devices/);
  });

  it('leaves every other path alone', async () => {
    const response = await fetch(`${origin}/api/device-tokens-other`, {
      signal: AbortSignal.timeout(2000),
    });
    expect(response.status).toBe(404);
  });
});
