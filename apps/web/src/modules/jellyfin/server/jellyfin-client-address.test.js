// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { parseTrustedProxies } from '../../../server/client-address.js';

// Jellyfin's sign-in budget (POST /Users/AuthenticateByName, 20 per 15 minutes) and its tracked
// client address key on the client address from VELVET_WEB_TRUSTED_PROXIES, never Express's
// req.ip or a raw X-Forwarded-For. The gateway hands the list over with its
// identity (configureJellyfinIdentity). The identity rejects every credential.

let jellyfinRoutes;
let server;

beforeEach(async () => {
  vi.resetModules();
  jellyfinRoutes = await import('./jellyfin-routes.js');
});

afterEach(async () => {
  if (server) {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    server = null;
  }
});

const rejectingIdentity = {
  resolveJellyfin: async () => ({ status: 'invalid' }),
  resolveCredential: async () => ({ status: 'invalid' }),
};

const start = async ({ trustedProxies, expressHops }) => {
  jellyfinRoutes.configureJellyfinIdentity({
    authMode: { authDisabled: false, startupError: null, warning: null },
    identity: rejectingIdentity,
    ...(trustedProxies === undefined
      ? {}
      : { trustedProxies: parseTrustedProxies(trustedProxies) }),
  });
  const app = express();
  app.set('trust proxy', expressHops);
  app.use('/jellyfin', jellyfinRoutes.default);
  server = http.createServer(app);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const origin = `http://127.0.0.1:${server.address().port}`;
  const signIn = (forwardedFor) =>
    fetch(`${origin}/jellyfin/Users/AuthenticateByName`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Forwarded-For': forwardedFor },
      body: JSON.stringify({ Username: 'viewer', Pw: 'wrong' }),
    }).then((response) => response.status);
  const me = (forwardedFor) =>
    fetch(`${origin}/jellyfin/Users/Me`, {
      headers: { 'X-Emby-Token': 'viewer:wrong', 'X-Forwarded-For': forwardedFor },
    }).then((response) => response.status);
  return { signIn, me };
};

const attempts = async (send, count, forwardedFor) => {
  const statuses = [];
  for (let attempt = 0; attempt < count; attempt += 1) {
    statuses.push(await send(forwardedFor(attempt)));
  }
  return statuses;
};

describe('the Jellyfin sign-in budget', () => {
  it('gives each user behind one CDN edge their own budget', async () => {
    const { signIn } = await start({
      trustedProxies: '127.0.0.1, 198.51.100.0/24',
      expressHops: 1,
    });
    const fromUser = (user) => () => `${user}, 198.51.100.20`;
    expect(await attempts(signIn, 20, fromUser('203.0.113.7'))).not.toContain(429);
    expect(await signIn(fromUser('203.0.113.7')())).toBe(429);
    expect(await signIn(fromUser('203.0.113.8')())).not.toBe(429);
  });

  it('keeps a direct caller that rotates X-Forwarded-For in one budget', async () => {
    const { signIn } = await start({ expressHops: 2 });
    expect(await attempts(signIn, 20, (n) => `203.0.113.${n + 1}`)).not.toContain(429);
    expect(await signIn('203.0.113.200')).toBe(429);
  });
});

describe('the tracked Jellyfin client address', () => {
  it('records the client behind a trusted proxy and CDN, not the raw header', async () => {
    const { me } = await start({ trustedProxies: '127.0.0.1, 198.51.100.0/24', expressHops: 1 });
    expect(await me('203.0.113.7, 198.51.100.20')).toBe(401);
    expect(jellyfinRoutes.getConnectedClients().map((client) => client.ip)).toEqual([
      '203.0.113.7',
    ]);
  });

  it("records a direct caller's own address, and keeps forged headers out of its device id", async () => {
    const { me } = await start({ expressHops: 1 });
    expect(await me('203.0.113.1')).toBe(401);
    expect(await me('203.0.113.2')).toBe(401);
    const clients = jellyfinRoutes.getConnectedClients();
    // Without a device id, the synthetic one comes from the user agent and the real address, so
    // rotating X-Forwarded-For neither hides the caller nor floods the table.
    expect(clients).toHaveLength(1);
    expect(clients[0].ip).toBe('127.0.0.1');
    expect(clients[0].requestCount).toBe(2);
  });
});
