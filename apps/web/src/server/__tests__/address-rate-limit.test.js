// @vitest-environment node
import fs from 'node:fs';
import http from 'node:http';
import { once } from 'node:events';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import express from 'express';
import { afterEach, describe, expect, it } from 'vitest';

import { addressRateLimit } from '../address-rate-limit.js';
import { createApiRateLimiter } from '../api-admission.js';
import { parseTrustedProxies } from '../client-address.js';

// Rate limits key on the socket peer, or on the forwarded client only behind
// the gateway trust (VELVET_WEB_BEHIND_PROXY, VELVET_WEB_TRUSTED_PROXIES), never on
// req.ip. The apps here set an
// Express hop count on purpose: under it req.ip is whatever X-Forwarded-For a caller sends, and the
// budgets must not follow it.

const __dirname = path.dirname(fileURLToPath(import.meta.url));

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

// Responses echo Express's req.ip so a test can show what a hop count alone would have trusted.
const start = async (limiter, { trustProxy = 1 } = {}) => {
  const app = express();
  app.set('trust proxy', trustProxy);
  app.use(limiter);
  app.use((req, res) => res.set('X-Test-Req-Ip', req.ip).sendStatus(200));
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const origin = `http://127.0.0.1:${server.address().port}`;
  const request = (forwardedFor, pathname = '/api/config') =>
    fetch(`${origin}${pathname}`, { headers: { 'X-Forwarded-For': forwardedFor } });
  const send = (forwardedFor, pathname) =>
    request(forwardedFor, pathname).then((response) => response.status);
  send.reqIp = (forwardedFor) =>
    request(forwardedFor).then((response) => response.headers.get('x-test-req-ip'));
  return send;
};

const rotate = async (send, count, pathname) => {
  const statuses = [];
  for (let attempt = 0; attempt < count; attempt += 1) {
    statuses.push(await send(`203.0.113.${attempt + 1}`, pathname));
  }
  return statuses;
};

describe('addressRateLimit', () => {
  // The factory owns the key. A caller's keyGenerator (or validate) is
  // ignored, so no limiter built through it can key on anything but the client address.
  it('keeps the address key when a caller passes its own keyGenerator', async () => {
    let calls = 0;
    const send = await start(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        keyGenerator: () => `rotating-${(calls += 1)}`,
        validate: { keyGeneratorIpFallback: true },
      })
    );
    expect([await send('203.0.113.1'), await send('203.0.113.2')]).toEqual([200, 429]);
    expect(calls).toBe(0);
  });

  it('keeps one budget for an untrusted peer that rotates X-Forwarded-For', async () => {
    const send = await start(addressRateLimit({ windowMs: 60_000, max: 2 }));
    expect(await rotate(send, 4)).toEqual([200, 200, 429, 429]);
  });

  it('budgets each forwarded client separately behind a trusted proxy', async () => {
    const send = await start(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        trustedProxies: parseTrustedProxies('127.0.0.1'),
      })
    );
    expect([
      await send('203.0.113.1'),
      await send('203.0.113.2'),
      await send('203.0.113.1'),
    ]).toEqual([200, 200, 429]);
  });
});

// A typical chain: user -> CDN -> reverse proxy -> Web. The test peer (127.0.0.1) plays the
// proxy, 198.51.100.0/24 the CDN's egress range. The proxy appends the address it saw, so a user
// arrives as "user, CDN edge" and a caller who skips the CDN as "anything, caller".
const CDN_EDGE = '198.51.100.20';
const OTHER_CDN_EDGE = '198.51.100.21';
const PROXY_AND_CDN = '127.0.0.1, 198.51.100.0/24';

describe('rate limits behind a CDN and a reverse proxy', () => {
  it('keys each user on their own address, not the CDN edge they share', async () => {
    const send = await start(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        trustedProxies: parseTrustedProxies(PROXY_AND_CDN),
      })
    );
    expect([
      await send(`203.0.113.7, ${CDN_EDGE}`),
      await send(`203.0.113.8, ${CDN_EDGE}`),
      // The same user through another edge is still the same user.
      await send(`203.0.113.7, ${OTHER_CDN_EDGE}`),
    ]).toEqual([200, 200, 429]);
    // A hop count of 1 would have keyed everyone behind that edge together.
    expect(await send.reqIp(`203.0.113.9, ${CDN_EDGE}`)).toBe(CDN_EDGE);
  });

  it('keys a caller that skips the CDN on its own address, whatever it forges', async () => {
    const send = await start(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        trustedProxies: parseTrustedProxies(PROXY_AND_CDN),
      }),
      { trustProxy: 2 }
    );
    // The proxy appended the caller's real address (192.0.2.50); the left entry is forged. A hop
    // count of 2 hands the forged entry to req.ip, but the budget stays on the caller.
    expect(await send.reqIp('203.0.113.1, 192.0.2.50')).toBe('203.0.113.1');
    expect([await send('203.0.113.2, 192.0.2.50'), await send('203.0.113.3, 192.0.2.50')]).toEqual([
      429, 429,
    ]);
  });

  it('ignores X-Forwarded-For from a caller that reaches Web directly', async () => {
    // The listed proxy lives elsewhere (10.0.0.5): this peer is a direct caller.
    const send = await start(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        trustedProxies: parseTrustedProxies('10.0.0.5, 198.51.100.0/24'),
      })
    );
    expect([
      await send(`203.0.113.1, ${CDN_EDGE}`),
      await send(`203.0.113.2, ${CDN_EDGE}`),
      await send(`203.0.113.3, ${OTHER_CDN_EDGE}`),
    ]).toEqual([200, 429, 429]);
  });
});

describe('API admission budgets', () => {
  it('keeps one browse budget for an untrusted peer that rotates X-Forwarded-For', async () => {
    // /api/version is a browse read; /api/config and /api/plugins take the playback budget.
    const send = await start(createApiRateLimiter({ browseMax: 2, playbackMax: 100 }));
    expect(await rotate(send, 4, '/api/version')).toEqual([200, 200, 429, 429]);
  });

  it('keeps one playback budget for an untrusted peer that rotates X-Forwarded-For', async () => {
    const send = await start(createApiRateLimiter({ browseMax: 100, playbackMax: 2 }));
    expect(await rotate(send, 4, '/api/plugins')).toEqual([200, 200, 429, 429]);
  });
});

describe('server.js rate limits', () => {
  const source = fs.readFileSync(path.resolve(__dirname, '../server.js'), 'utf8');

  it('builds every limiter with the address key, never the default req.ip key', () => {
    expect(source).not.toMatch(/\brateLimit\(/);
    expect(source).toMatch(/const authRateLimiter = addressRateLimit\(/);
    expect(source).toMatch(/const adminRateLimiter = addressRateLimit\(/);
  });

  it('passes the trusted proxies to the auth and admin limiters', () => {
    for (const name of ['authRateLimiter', 'adminRateLimiter']) {
      const start = source.indexOf(`const ${name} = addressRateLimit(`);
      const block = source.slice(start, source.indexOf('});', start));
      expect(block, name).toContain('trustedProxies: WEB_TRUST');
    }
  });
});
