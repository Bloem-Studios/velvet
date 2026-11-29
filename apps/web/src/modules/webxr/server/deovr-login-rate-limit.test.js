// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { parseTrustedProxies } from '../../../server/client-address.js';
import { createDeoVRMediaGrants, createDeoVRRouter } from './deovr-protocol-routes.js';

// DeoVR's failed-login budget (20 rejected credentials per 15 minutes) keys on the client address
// from VELVET_WEB_TRUSTED_PROXIES, never Express's req.ip. Each test sets the
// Express hop count that used to make req.ip forgeable, to show the key no longer depends on it.
// The identity rejects every credential, so only the limiter can answer 429.

const servers = [];
afterEach(async () => {
  await Promise.all(
    servers.splice(0).map(
      (server) =>
        new Promise((resolve) => {
          server.closeAllConnections();
          server.close(resolve);
        })
    )
  );
});

const start = async ({ trustedProxies, expressHops }) => {
  const app = express();
  app.set('trust proxy', expressHops);
  app.use(
    '/deovr',
    createDeoVRRouter({
      catalog: {},
      playback: {},
      identity: { authDisabled: false, resolveDeoVR: async () => ({ status: 'invalid' }) },
      grants: createDeoVRMediaGrants({ secret: 'deovr-limit-test-secret-0123456789abcdef' }),
      publicUrl: 'https://velvet.example',
      logger: { error: vi.fn(), warn: vi.fn() },
      ...(trustedProxies === undefined
        ? {}
        : { trustedProxies: parseTrustedProxies(trustedProxies) }),
    })
  );
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const origin = `http://127.0.0.1:${server.address().port}`;
  return (forwardedFor) =>
    fetch(`${origin}/deovr/video/22222222-2222-4222-8222-222222222222`, {
      headers: { 'X-DeoVR-Token': 'guess:wrong', 'X-Forwarded-For': forwardedFor },
    }).then((response) => response.status);
};

const reject = async (send, count, forwardedFor) => {
  const statuses = [];
  for (let attempt = 0; attempt < count; attempt += 1) {
    statuses.push(await send(forwardedFor(attempt)));
  }
  return statuses;
};

describe('the DeoVR failed-login budget', () => {
  it('gives each user behind one CDN edge their own budget', async () => {
    const send = await start({
      trustedProxies: '127.0.0.1, 198.51.100.0/24',
      expressHops: 1,
    });
    const fromUser = (user) => () => `${user}, 198.51.100.20`;
    expect(new Set(await reject(send, 20, fromUser('203.0.113.7')))).toEqual(new Set([401]));
    expect(await send(fromUser('203.0.113.7')())).toBe(429);
    expect(await send(fromUser('203.0.113.8')())).toBe(401);
  });

  it('keeps a direct caller that rotates X-Forwarded-For in one budget', async () => {
    const send = await start({ expressHops: 2 });
    expect(new Set(await reject(send, 20, (n) => `203.0.113.${n + 1}`))).toEqual(new Set([401]));
    expect(await send('203.0.113.200')).toBe(429);
  });

  it('keys a caller through the proxy on the address the proxy saw, whatever it forges', async () => {
    const send = await start({ trustedProxies: '127.0.0.1', expressHops: 2 });
    const forged = (n) => `203.0.113.${n + 1}, 192.0.2.50`;
    expect(new Set(await reject(send, 20, forged))).toEqual(new Set([401]));
    expect(await send(forged(100))).toBe(429);
  });
});
