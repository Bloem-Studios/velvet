// @vitest-environment node
import fs from 'node:fs';
import vm from 'node:vm';
import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { createApiRateLimiter } from '../api-admission.js';
import { createDeviceIdentity } from '../device-identity.js';
import {
  PERSONALIZATION_PIN_MAX_BODY_BYTES,
  PERSONALIZATION_PIN_VERIFY_PATH,
  createPersonalizationPinBodyParser,
  retiredGatewayPinWarning,
} from '../personalization-pin-routes.js';
import { parseTrustedProxies, pinBudgetAddress, pinClientKey } from '../pin-client-address.js';
import { createBrowserGatewayRoutes } from '../velvet-gateway-routes.js';
import { createVelvetServerGateway } from '../velvet-server-gateway.js';

const serverSource = fs.readFileSync(new URL('../server.js', import.meta.url), 'utf8');
const STATUS_PATH = '/api/v1/account/personalization-pin';

const requireAuth = (() => {
  const start = serverSource.indexOf('const requireAuth =');
  const end = serverSource.indexOf('// Unified auth user accessor', start);
  return vm.runInNewContext(`${serverSource.slice(start, end)}\nrequireAuth`, {
    deviceIdentity: createDeviceIdentity({ authDisabled: false }),
  });
})();

const servers = [];
afterEach(async () => {
  vi.restoreAllMocks();
  await Promise.all(servers.splice(0).map((server) => new Promise((done) => server.close(done))));
});

// The gateway as server.js mounts it: trust proxy 1, the shared admission, the route table with
// the bounded PIN parser, and a viewer session.
// The server listens dual-stack, so two direct peers can be told apart: 127.0.0.1 (seen as
// ::ffff:127.0.0.1) and ::1.
const startGateway = async ({ attempts = 3, trustedProxies = '' } = {}) => {
  const upstream = vi.fn(async (request) =>
    request.method === 'POST' ? Response.json({ valid: false }) : Response.json({ required: true })
  );
  const app = express();
  app.set('trust proxy', 1);
  app.use((req, _res, next) => {
    req.session = { user: { id: 'viewer', roles: ['user'] }, tokens: { access_token: 'v' } };
    next();
  });
  app.use(
    createBrowserGatewayRoutes({
      requireAuth,
      requireAdmin: (_req, _res, next) => next(),
      admission: createApiRateLimiter({ personalizationPinMax: attempts, trustedProxies }),
      gateway: createVelvetServerGateway({ origin: 'http://server.invalid', fetchImpl: upstream }),
      bodyParsers: { personalizationPin: createPersonalizationPinBodyParser() },
    })
  );
  const server = app.listen(0, '::');
  servers.push(server);
  await new Promise((resolve) => server.once('listening', resolve));
  const port = server.address().port;
  const hosts = { ipv4: `http://127.0.0.1:${port}`, ipv6: `http://[::1]:${port}` };
  const verify = (body, { from = 'ipv4', forwardedFor } = {}) =>
    fetch(`${hosts[from]}${PERSONALIZATION_PIN_VERIFY_PATH}`, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        ...(forwardedFor ? { 'x-forwarded-for': forwardedFor } : {}),
      },
      body,
    });
  const status = (from = 'ipv4') => fetch(`${hosts[from]}${STATUS_PATH}`);
  return { upstream, verify, status };
};
const wrong = JSON.stringify({ pin: '0000' });
const right = JSON.stringify({ pin: '4826' });

describe('personalization PIN through the Web gateway', () => {
  it('answers a malformed body with a generic envelope and never logs or echoes it', async () => {
    const stderr = vi.spyOn(process.stderr, 'write');
    const consoleError = vi.spyOn(console, 'error');
    const { upstream, verify } = await startGateway({ attempts: 30 });

    for (const body of ['4826', '"4826"', '{"pin":"4826"', 'pin=4826']) {
      const response = await verify(body);
      const text = await response.text();
      expect(response.status, body).toBe(400);
      expect(response.headers.get('cache-control')).toBe('no-store');
      expect(JSON.parse(text).error).toMatchObject({ code: 'invalid_request' });
      expect(text).not.toContain('4826');
    }
    const oversized = await verify(
      JSON.stringify({ pin: '1'.repeat(PERSONALIZATION_PIN_MAX_BODY_BYTES) })
    );
    expect(oversized.status).toBe(413);
    expect(upstream).not.toHaveBeenCalled();

    const written = [...stderr.mock.calls, ...consoleError.mock.calls].flat().map(String).join('');
    expect(written).not.toContain('4826');
    expect(written).not.toContain('SyntaxError');
  });

  it('forwards a well-formed PIN to Velvet Server with the session credential', async () => {
    const { upstream, verify } = await startGateway();
    const response = await verify(JSON.stringify({ pin: '4826' }));
    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe('no-store');
    const forwarded = upstream.mock.calls.at(-1)[0];
    expect(forwarded.url).toBe(`http://server.invalid${PERSONALIZATION_PIN_VERIFY_PATH}`);
    expect(forwarded.headers.get('authorization')).toBe('Bearer v');
    expect(await forwarded.json()).toEqual({ pin: '4826' });
  });

  it('budgets verify attempts per direct client address, not the status read', async () => {
    const { upstream, verify, status } = await startGateway({ attempts: 3 });
    for (let attempt = 0; attempt < 3; attempt += 1) {
      expect((await verify(wrong)).status).toBe(200);
    }
    const limited = await verify(right);
    expect(limited.status).toBe(429);
    expect(Number(limited.headers.get('retry-after'))).toBeGreaterThan(0);
    expect(limited.headers.get('cache-control')).toBe('no-store');
    expect((await limited.json()).error).toMatchObject({
      code: 'personalization_pin_rate_limited',
    });
    expect(upstream).toHaveBeenCalledTimes(3);

    // Another client address keeps its own budget, and reads stay open.
    expect((await verify(right, { from: 'ipv6' })).status).toBe(200);
    expect((await status()).status).toBe(200);
  });

  it('ignores X-Forwarded-For from an untrusted peer: no fresh budget, no charge to another', async () => {
    const { verify } = await startGateway({ attempts: 3 });
    // A caller rotating forged addresses stays in its own bucket.
    for (const forged of ['198.51.100.1', '198.51.100.2', '198.51.100.3']) {
      expect((await verify(wrong, { from: 'ipv6', forwardedFor: forged })).status).toBe(200);
    }
    expect((await verify(right, { from: 'ipv6', forwardedFor: '198.51.100.4' })).status).toBe(429);
    // Naming another viewer's address spent nothing of theirs.
    for (let attempt = 0; attempt < 3; attempt += 1) {
      expect(
        (await verify(wrong, { from: 'ipv6', forwardedFor: '127.0.0.1, 127.0.0.1' })).status
      ).toBe(429);
    }
    expect((await verify(right, { from: 'ipv4' })).status).toBe(200);
  });

  it('reads X-Forwarded-For only from an explicitly trusted proxy', async () => {
    const { verify } = await startGateway({ attempts: 2, trustedProxies: '::1' });
    // Behind the trusted proxy (::1), each forwarded client has its own budget.
    for (const client of ['198.51.100.1', '198.51.100.2']) {
      expect((await verify(wrong, { from: 'ipv6', forwardedFor: client })).status).toBe(200);
      expect((await verify(wrong, { from: 'ipv6', forwardedFor: client })).status).toBe(200);
      expect((await verify(right, { from: 'ipv6', forwardedFor: client })).status).toBe(429);
    }
    // The rightmost untrusted hop counts: a forged left-hand entry does not move the bucket.
    expect(
      (await verify(right, { from: 'ipv6', forwardedFor: '203.0.113.9, 198.51.100.1' })).status
    ).toBe(429);
    // An untrusted peer's header is still ignored.
    expect((await verify(wrong, { from: 'ipv4', forwardedFor: '198.51.100.7' })).status).toBe(200);
    expect((await verify(wrong, { from: 'ipv4', forwardedFor: '198.51.100.8' })).status).toBe(200);
    expect((await verify(right, { from: 'ipv4', forwardedFor: '198.51.100.9' })).status).toBe(429);
  });
});

describe('the personalization PIN client address', () => {
  it('normalises IPv4-mapped addresses and folds IPv6 to its /64', () => {
    expect(pinBudgetAddress('::ffff:192.0.2.7')).toBe('192.0.2.7');
    expect(pinBudgetAddress('192.0.2.7')).toBe('192.0.2.7');
    expect(pinBudgetAddress('2001:db8:1:2:aaaa::1')).toBe('2001:db8:1:2::/64');
    expect(pinBudgetAddress('2001:db8:1:2:ffff:ffff:ffff:ffff')).toBe('2001:db8:1:2::/64');
    expect(pinBudgetAddress('2001:DB8::1')).toBe('2001:db8:0:0::/64');
    expect(pinBudgetAddress('::1')).toBe('0:0:0:0::/64');
    expect(pinBudgetAddress('fe80::1%en0')).toBe('fe80:0:0:0::/64');
    expect(pinBudgetAddress('')).toBe('unknown');
  });

  it('keys on the direct peer unless it is a trusted proxy', () => {
    const request = (peer, forwarded) => ({
      socket: { remoteAddress: peer },
      headers: forwarded ? { 'x-forwarded-for': forwarded } : {},
    });
    const none = parseTrustedProxies('');
    const proxies = parseTrustedProxies('10.0.0.0/8, 192.0.2.1');
    expect(pinClientKey(request('::ffff:203.0.113.5', '198.51.100.1'), none)).toBe('203.0.113.5');
    expect(pinClientKey(request('192.0.2.1', '198.51.100.1'), proxies)).toBe('198.51.100.1');
    expect(pinClientKey(request('192.0.2.1', '198.51.100.1, 10.1.2.3'), proxies)).toBe(
      '198.51.100.1'
    );
    expect(pinClientKey(request('192.0.2.1', 'not-an-address'), proxies)).toBe('192.0.2.1');
    expect(pinClientKey(request('192.0.2.2', '198.51.100.1'), proxies)).toBe('192.0.2.2');
    expect(() => parseTrustedProxies('proxy.example')).toThrow();
    expect(() => parseTrustedProxies('10.0.0.0/33')).toThrow();
  });

  it.each([
    '127.0.0.1/',
    '127.0.0.1/abc',
    '127.0.0.1/33',
    '127.0.0.1/-1',
    '127.0.0.1 /8',
    '::1/',
    '::1/129',
  ])('refuses the malformed trusted proxy %j instead of trusting more peers', (entry) => {
    expect(() => parseTrustedProxies(entry)).toThrow('VELVET_WEB_TRUSTED_PROXIES');
  });

  // A /0 prefix, or a length written with leading zeros ("/00" read as
  // /0), would trust every peer.
  it.each(['0.0.0.0/0', '10.0.0.0/0', '10.0.0.0/00', '10.0.0.0/08', '::/0', '::1/0128'])(
    'refuses the trust-everything or zero-padded prefix %j',
    (entry) => {
      expect(() => parseTrustedProxies(entry)).toThrow('VELVET_WEB_TRUSTED_PROXIES');
    }
  );

  it('keeps a valid prefix to the peers it names', () => {
    const request = (peer) => ({
      socket: { remoteAddress: peer },
      headers: { 'x-forwarded-for': '198.51.100.1' },
    });
    const proxies = parseTrustedProxies('10.0.0.0/8');
    expect(pinClientKey(request('10.200.0.1'), proxies)).toBe('198.51.100.1');
    expect(pinClientKey(request('8.8.8.8'), proxies)).toBe('8.8.8.8');
  });

  // Every spelling of an IPv4-mapped IPv6 address is that IPv4
  // address, so mapped clients never share one ::/64 budget.
  it.each([
    '::ffff:192.0.2.1',
    '::FFFF:192.0.2.1',
    '::ffff:c000:201',
    '::FFFF:C000:0201',
    '0:0:0:0:0:ffff:c000:201',
    '0:0:0:0:0:ffff:192.0.2.1',
  ])('budgets the IPv4-mapped spelling %s as its IPv4 address', (address) => {
    expect(pinBudgetAddress(address)).toBe('192.0.2.1');
  });

  it('keeps non-mapped IPv6 with an embedded IPv4 tail in its own /64', () => {
    expect(pinBudgetAddress('64:ff9b::192.0.2.1')).toBe('64:ff9b:0:0::/64');
    expect(pinBudgetAddress('::ffff:0:c000:201')).toBe('0:0:0:0::/64');
  });

  it('reads an IPv4-mapped trusted proxy entry as the IPv4 entry it maps', () => {
    const request = (peer) => ({
      socket: { remoteAddress: peer },
      headers: { 'x-forwarded-for': '198.51.100.1' },
    });
    for (const entry of ['::ffff:127.0.0.1/128', '::ffff:7f00:1/128', '::ffff:7f00:1']) {
      const proxies = parseTrustedProxies(entry);
      expect(pinClientKey(request('127.0.0.1'), proxies), entry).toBe('198.51.100.1');
      expect(pinClientKey(request('::ffff:7f00:1'), proxies), entry).toBe('198.51.100.1');
      expect(pinClientKey(request('127.0.0.2'), proxies), entry).toBe('127.0.0.2');
    }
    const range = parseTrustedProxies('::ffff:10.0.0.0/104');
    expect(pinClientKey(request('10.1.2.3'), range)).toBe('198.51.100.1');
    expect(pinClientKey(request('11.0.0.1'), range)).toBe('11.0.0.1');
    // A mapped prefix shorter than /97 would reach outside the IPv4 address it names.
    expect(() => parseTrustedProxies('::ffff:0:0/96')).toThrow('VELVET_WEB_TRUSTED_PROXIES');
    expect(() => parseTrustedProxies('::ffff:7f00:1/64')).toThrow('VELVET_WEB_TRUSTED_PROXIES');
  });

  it('fails gateway startup on a malformed trusted proxy list', () => {
    expect(() => createApiRateLimiter({ trustedProxies: '127.0.0.1/' })).toThrow(
      'VELVET_WEB_TRUSTED_PROXIES'
    );
    // "127.0.0.1/" was read as /0 before: it must never trust an arbitrary IPv4 peer.
    expect(() => parseTrustedProxies('127.0.0.1/8, ::1/128')).not.toThrow();
  });
});

describe('the retired gateway PIN setting', () => {
  it('is reported by name at startup, never by value, and never read as a fallback', () => {
    const warning = retiredGatewayPinWarning({ STEALTH_PIN: '913507' });
    expect(warning).toContain('STEALTH_PIN');
    expect(warning).toContain('VELVET_PERSONALIZATION_PIN');
    expect(warning).not.toContain('913507');
    expect(retiredGatewayPinWarning({})).toBeNull();
    expect(retiredGatewayPinWarning({ STEALTH_PIN: '  ' })).toBeNull();

    expect(serverSource).toContain('retiredGatewayPinWarning(process.env)');
    expect(serverSource).not.toContain('STEALTH_PIN');
  });
});
