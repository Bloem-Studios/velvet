// @vitest-environment node
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import { once } from 'node:events';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import express from 'express';
import session from 'express-session';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { addressRateLimit } from '../address-rate-limit.js';
import { sessionCookieClearOptions } from '../browser-session.js';
import {
  applyGatewayTrust,
  clientAddressKey,
  describeGatewayTrust,
  gatewayTrustFromEnv,
  parseTrustedProxies,
  publicPeerWarning,
  retiredTrustProxyWarning,
} from '../client-address.js';

// VELVET_WEB_BEHIND_PROXY=true. The direct peer is one trusted reverse proxy whatever its
// address (Docker network addresses change); from it Web takes the rightmost X-Forwarded-For,
// X-Forwarded-Proto and X-Forwarded-Host, and trusts no further hop unless VELVET_WEB_TRUSTED_PROXIES
// lists it (CDN egress ranges). Neither set: no forwarded header is trusted.

const listOnlyCases = JSON.parse(
  fs.readFileSync(
    path.join(path.dirname(fileURLToPath(import.meta.url)), 'fixtures/list-only-trust.json'),
    'utf8'
  )
);

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');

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

const listen = async (app) => {
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return `http://127.0.0.1:${server.address().port}`;
};

const BEHIND_PROXY = { VELVET_WEB_BEHIND_PROXY: 'true' };

// A request as Express sees it from a given peer, under the trust policy (no socket needed, so
// the peer can be any address).
const requestFrom = (trust, peer, headers = {}) => {
  const app = applyGatewayTrust(express(), trust);
  const request = Object.create(app.request);
  request.socket = { remoteAddress: peer, encrypted: false };
  request.connection = request.socket;
  request.headers = Object.fromEntries(
    Object.entries({ host: 'web:3000', ...headers }).map(([name, value]) => [
      name.toLowerCase(),
      value,
    ])
  );
  return request;
};

const FORWARDED = {
  'X-Forwarded-For': '203.0.113.66, 198.51.100.7',
  'X-Forwarded-Proto': 'http, https',
  'X-Forwarded-Host': 'evil.example, velvet.example',
};

describe('gatewayTrustFromEnv', () => {
  it.each(['true', 'TRUE', ' yes ', '1', 'Yes'])('turns behind-proxy on for %j', (value) => {
    expect(gatewayTrustFromEnv({ VELVET_WEB_BEHIND_PROXY: value }).behindProxy).toBe(true);
  });

  it.each([undefined, '', '  '])('leaves it off when unset (%j)', (value) => {
    expect(gatewayTrustFromEnv({ VELVET_WEB_BEHIND_PROXY: value }).behindProxy).toBe(false);
  });

  it.each(['false', '0', 'no', 'on', 'enabled', 'treu'])('refuses %j', (value) => {
    expect(() => gatewayTrustFromEnv({ VELVET_WEB_BEHIND_PROXY: value })).toThrow(
      /VELVET_WEB_BEHIND_PROXY/
    );
  });

  it('never echoes the refused value', () => {
    expect(() => gatewayTrustFromEnv({ VELVET_WEB_BEHIND_PROXY: 'secret-ish' })).toThrow(
      expect.objectContaining({ message: expect.not.stringContaining('secret-ish') })
    );
  });

  it('still refuses a malformed trusted proxy list', () => {
    expect(() =>
      gatewayTrustFromEnv({ ...BEHIND_PROXY, VELVET_WEB_TRUSTED_PROXIES: '10.0.0.0/0' })
    ).toThrow(/VELVET_WEB_TRUSTED_PROXIES/);
  });

  it('fails gateway startup on an invalid value, without echoing it', () => {
    const result = spawnSync(process.execPath, ['src/server/server.js'], {
      cwd: webRoot,
      env: {
        PATH: process.env.PATH,
        HOME: process.env.HOME,
        NODE_ENV: 'test',
        PORT: '0',
        VELVET_WEB_BEHIND_PROXY: 'maybe-later',
      },
      encoding: 'utf8',
      timeout: 30_000,
    });
    expect(result.status).toBe(1);
    expect(result.stdout + result.stderr).toContain('VELVET_WEB_BEHIND_PROXY');
    expect(result.stdout + result.stderr).not.toContain('maybe-later');
  });
});

describe('behind-proxy: the direct peer is the proxy, whatever its address', () => {
  it.each(['172.18.0.5', '10.89.0.3', 'fd00:abcd::5', '2001:db8::7', '::ffff:172.18.0.5'])(
    'takes the rightmost forwarded client, protocol and host from %s',
    (peer) => {
      const trust = gatewayTrustFromEnv(BEHIND_PROXY);
      const request = requestFrom(trust, peer, FORWARDED);
      expect(clientAddressKey(request, trust)).toBe('198.51.100.7');
      expect(request.ip).toBe('198.51.100.7');
      expect(request.protocol).toBe('https');
      expect(request.secure).toBe(true);
      expect(request.host).toBe('velvet.example');
      expect(request.hostname).toBe('velvet.example');
    }
  );

  it('trusts no hop past the proxy without a list', () => {
    const trust = gatewayTrustFromEnv(BEHIND_PROXY);
    // The rightmost entry is what the proxy saw; everything left of it is the client's to write.
    const request = requestFrom(trust, '172.18.0.5', {
      'X-Forwarded-For': '10.0.0.1, 127.0.0.1, 198.51.100.7',
    });
    expect(clientAddressKey(request, trust)).toBe('198.51.100.7');
    expect(request.ip).toBe('198.51.100.7');
  });

  it('falls back to the peer when the proxy sent no usable X-Forwarded-For', () => {
    const trust = gatewayTrustFromEnv(BEHIND_PROXY);
    expect(clientAddressKey(requestFrom(trust, '172.18.0.5'), trust)).toBe('172.18.0.5');
    expect(
      clientAddressKey(requestFrom(trust, '172.18.0.5', { 'X-Forwarded-For': 'unknown' }), trust)
    ).toBe('172.18.0.5');
  });
});

describe('behind-proxy with a CDN list', () => {
  const trust = gatewayTrustFromEnv({
    ...BEHIND_PROXY,
    VELVET_WEB_TRUSTED_PROXIES: '198.51.100.0/24, 2001:db8:cd::/48',
  });

  it('walks past listed CDN hops and stops at the first unlisted address', () => {
    const request = requestFrom(trust, '172.18.0.5', {
      'X-Forwarded-For': '192.0.2.66, 203.0.113.7, 198.51.100.20',
    });
    expect(clientAddressKey(request, trust)).toBe('203.0.113.7');
    expect(request.ip).toBe('203.0.113.7');
  });

  it('stops at a caller that skipped the CDN, whatever it forged further left', () => {
    const request = requestFrom(trust, '172.18.0.5', {
      'X-Forwarded-For': '203.0.113.7, 198.51.100.20, 192.0.2.50',
    });
    expect(clientAddressKey(request, trust)).toBe('192.0.2.50');
    expect(request.ip).toBe('192.0.2.50');
  });

  it('walks an IPv6 CDN hop too', () => {
    const request = requestFrom(trust, 'fd00::5', {
      'X-Forwarded-For': '203.0.113.7, 2001:db8:cd::20',
    });
    expect(clientAddressKey(request, trust)).toBe('203.0.113.7');
  });
});

describe('neither setting: unchanged and fail-safe', () => {
  it('ignores every forwarded header from any peer', () => {
    const trust = gatewayTrustFromEnv({});
    for (const peer of ['172.18.0.5', '127.0.0.1', '2001:db8::7']) {
      const request = requestFrom(trust, peer, FORWARDED);
      expect(clientAddressKey(request, trust)).toBe(
        clientAddressKey(request, parseTrustedProxies(''))
      );
      expect(request.ip).toBe(peer);
      expect(request.protocol).toBe('http');
      expect(request.secure).toBe(false);
      expect(request.host).toBe('web:3000');
    }
  });

  // List-only (and neither setting) must stay exactly as before. The expected values
  // were recorded by running 3d66b922's client-address.js (fixtures/list-only-trust.json).
  it.each(
    listOnlyCases.cases.map((entry) => [`${entry.list ? 'list' : 'none'}: ${entry.name}`, entry])
  )('matches the recorded list-only trust (%s)', (_label, { list, peer, headers, expected }) => {
    for (const trust of [
      gatewayTrustFromEnv({ VELVET_WEB_TRUSTED_PROXIES: list }),
      parseTrustedProxies(list),
    ]) {
      const request = requestFrom(trust, peer, headers);
      expect({
        ip: request.ip,
        ips: request.ips,
        protocol: request.protocol,
        secure: request.secure,
        host: request.host,
        key: clientAddressKey(request, trust),
      }).toEqual(expected);
    }
  });
});

describe('behind-proxy over a real socket', () => {
  it('keeps one peer rotating forged left-hand entries in one bucket', async () => {
    const app = applyGatewayTrust(express(), gatewayTrustFromEnv(BEHIND_PROXY));
    app.use(
      addressRateLimit({
        windowMs: 60_000,
        max: 1,
        trustedProxies: gatewayTrustFromEnv(BEHIND_PROXY),
      })
    );
    app.use((_req, res) => res.sendStatus(200));
    const origin = await listen(app);
    const send = (forwardedFor) =>
      fetch(`${origin}/`, { headers: { 'X-Forwarded-For': forwardedFor } }).then((r) => r.status);
    expect([
      await send('203.0.113.1, 192.0.2.50'),
      await send('203.0.113.2, 192.0.2.50'),
      await send('203.0.113.3, 10.0.0.1, 192.0.2.50'),
    ]).toEqual([200, 429, 429]);
    // Another client the proxy appended keeps its own budget.
    expect(await send('203.0.113.1, 192.0.2.51')).toBe(200);
  });

  const startSession = async (env) => {
    const app = applyGatewayTrust(express(), gatewayTrustFromEnv(env));
    app.use(
      session({
        secret: 'behind-proxy-test-secret-0123456789',
        resave: false,
        saveUninitialized: true,
        name: 'velvet.sid',
        cookie: { httpOnly: true, sameSite: 'lax', secure: 'auto' },
      })
    );
    app.get('/login', (req, res) => {
      req.session.user = 'viewer';
      res.json({ clear: sessionCookieClearOptions(req) });
    });
    const origin = await listen(app);
    return async (headers) => {
      const response = await fetch(`${origin}/login`, { headers });
      return {
        secureCookie: /;\s*Secure/i.test(response.headers.get('set-cookie') || ''),
        clear: (await response.json()).clear,
      };
    };
  };

  it('marks the session cookie Secure from the proxy https, and logout clears it to match', async () => {
    const login = await startSession(BEHIND_PROXY);
    const viaHttps = await login({ 'X-Forwarded-Proto': 'https' });
    expect(viaHttps.secureCookie).toBe(true);
    expect(viaHttps.clear).toEqual({ httpOnly: true, sameSite: 'lax', path: '/', secure: true });
    // A forged https in front of the proxy's own http does not count.
    const forged = await login({ 'X-Forwarded-Proto': 'https, http' });
    expect(forged.secureCookie).toBe(false);
    expect(forged.clear.secure).toBe(false);
  });

  it('never marks it Secure from a claimed https with neither setting', async () => {
    const login = await startSession({});
    const claimed = await login({ 'X-Forwarded-Proto': 'https' });
    expect(claimed.secureCookie).toBe(false);
    expect(claimed.clear.secure).toBe(false);
  });
});

describe('the startup mode line', () => {
  it.each([
    [{}, /no forwarded headers/i],
    [BEHIND_PROXY, /behind one reverse proxy/i],
    [
      { ...BEHIND_PROXY, VELVET_WEB_TRUSTED_PROXIES: '198.51.100.0/24 2001:db8::/32' },
      /plus 2 listed/i,
    ],
    [{ VELVET_WEB_TRUSTED_PROXIES: '10.0.0.5, 10.0.1.0/24, 10.0.2.0/24' }, /only from 3 listed/i],
  ])('names the mode for %j', (env, mode) => {
    const line = describeGatewayTrust(gatewayTrustFromEnv(env));
    expect(line).toMatch(mode);
    // Configuration only: never an address from the list or a header.
    expect(line).not.toMatch(/198\.51|2001:db8|10\.0\./);
  });

  it('is logged once at startup, always visible', () => {
    const source = fs.readFileSync(path.join(webRoot, 'src/server/server.js'), 'utf8');
    expect(source).toContain('logger.notice(describeGatewayTrust(WEB_TRUST))');
    expect(source).toContain('gatewayTrustFromEnv(process.env)');
  });
});

describe('the public-peer warning', () => {
  const run = (trust, peers) => {
    const warn = vi.fn();
    const middleware = publicPeerWarning(trust, warn);
    for (const peer of peers) {
      const next = vi.fn();
      middleware(
        { socket: { remoteAddress: peer }, headers: { 'x-forwarded-for': 'leak-me' } },
        {},
        next
      );
      expect(next).toHaveBeenCalledOnce();
    }
    return warn;
  };

  it('fires once when behind-proxy sees a request straight from a public address', () => {
    const warn = run(gatewayTrustFromEnv(BEHIND_PROXY), [
      '172.18.0.5',
      '203.0.113.9',
      '198.51.100.4',
      '2001:db8::9',
    ]);
    expect(warn).toHaveBeenCalledOnce();
    const [message] = warn.mock.calls[0];
    expect(message).toMatch(/VELVET_WEB_BEHIND_PROXY/);
    expect(message).not.toMatch(/203\.0\.113\.9|leak-me/);
  });

  it.each([
    '127.0.0.1',
    '::1',
    '10.1.2.3',
    '172.16.0.1',
    '192.168.1.5',
    '100.64.0.7',
    '169.254.1.1',
    'fd12::5',
    'fe80::1',
    '::ffff:172.18.0.5',
  ])('stays quiet for the private or loopback peer %s', (peer) => {
    expect(run(gatewayTrustFromEnv(BEHIND_PROXY), [peer, peer])).not.toHaveBeenCalled();
  });

  it('stays quiet outside behind-proxy mode', () => {
    expect(run(gatewayTrustFromEnv({}), ['203.0.113.9'])).not.toHaveBeenCalled();
    expect(
      run(gatewayTrustFromEnv({ VELVET_WEB_TRUSTED_PROXIES: '10.0.0.5' }), ['203.0.113.9'])
    ).not.toHaveBeenCalled();
  });
});

describe('the retired VELVET_WEB_TRUST_PROXY setting', () => {
  it('points at VELVET_WEB_BEHIND_PROXY', () => {
    const warning = retiredTrustProxyWarning({ VELVET_WEB_TRUST_PROXY: '1' });
    expect(warning).toContain('VELVET_WEB_BEHIND_PROXY');
    expect(warning).not.toMatch(/\b1\b/);
  });
});

describe('private peers', () => {
  it.each(['172.17.0.1', '127.0.0.1', '10.0.0.9', '192.168.1.2', '100.64.0.7', 'fd00::5'])(
    'trusts the private peer %s as the proxy, and stays quiet about it',
    (peer) => {
      const trust = gatewayTrustFromEnv(BEHIND_PROXY);
      const request = requestFrom(trust, peer, { 'X-Forwarded-For': '203.0.113.7' });
      expect(clientAddressKey(request, trust)).toBe('203.0.113.7');
      const warn = vi.fn();
      publicPeerWarning(trust, warn)(request, {}, () => {});
      expect(warn).not.toHaveBeenCalled();
    }
  );

  it('logs the startup notice with the safety condition, from the real gateway', async () => {
    const { spawn } = await import('node:child_process');
    const child = spawn(process.execPath, ['src/server/server.js'], {
      cwd: webRoot,
      env: {
        PATH: process.env.PATH,
        HOME: process.env.HOME,
        NODE_ENV: 'test',
        HOST: '127.0.0.1',
        PORT: '0',
        VELVET_WEB_BEHIND_PROXY: 'true',
      },
    });
    let output = '';
    const notice = await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`no notice in: ${output}`)), 30_000);
      const read = (chunk) => {
        output += chunk;
        const line = output.split('\n').find((entry) => entry.includes('Gateway trust'));
        if (line) {
          clearTimeout(timer);
          resolve(JSON.parse(line));
        }
      };
      child.stdout.on('data', read);
      child.stderr.on('data', read);
      child.once('exit', () => {
        clearTimeout(timer);
        reject(new Error(`exited before the notice: ${output}`));
      });
    }).finally(() => child.kill('SIGKILL'));
    expect(notice.level).toBe('notice');
    expect(notice.message).toMatch(/behind one reverse proxy/i);
    expect(notice.message).toMatch(/reachable only by the proxy/i);
  });
});

describe('WebSocket protocols from Traefik (round 1)', () => {
  it.each([
    ['wss', 'https', true],
    ['WSS', 'https', true],
    ['ws', 'http', false],
    ['https, wss', 'https', true],
    ['wss, ws', 'http', false],
  ])('reads X-Forwarded-Proto %j as %s', (proto, protocol, secure) => {
    const trust = gatewayTrustFromEnv(BEHIND_PROXY);
    const request = requestFrom(trust, '172.18.0.5', { 'X-Forwarded-Proto': proto });
    expect(request.protocol).toBe(protocol);
    expect(request.secure).toBe(secure);
  });

  it('marks the session cookie Secure behind a TLS WebSocket upgrade', async () => {
    const app = applyGatewayTrust(express(), gatewayTrustFromEnv(BEHIND_PROXY));
    app.use(
      session({
        secret: 'behind-proxy-test-secret-0123456789',
        resave: false,
        saveUninitialized: true,
        name: 'velvet.sid',
        cookie: { httpOnly: true, sameSite: 'lax', secure: 'auto' },
      })
    );
    app.get('/login', (req, res) => {
      req.session.user = 'viewer';
      res.json({ clear: sessionCookieClearOptions(req) });
    });
    const origin = await listen(app);
    const response = await fetch(`${origin}/login`, { headers: { 'X-Forwarded-Proto': 'wss' } });
    expect(response.headers.get('set-cookie')).toMatch(/;\s*Secure/i);
    expect((await response.json()).clear.secure).toBe(true);
  });
});

describe('unusual rightmost entries behind the proxy (round 1)', () => {
  // Traefik and nginx write bare addresses. Anything else in the proxy's own entry is not an
  // address Web can key on, so it falls back to the proxy, which never lets a client pick its key.
  it.each(['203.0.113.7:4711', '[2001:db8::7]:443', '[2001:db8::7]', 'unknown'])(
    'keys %j on the proxy, and req.ip agrees',
    (rightmost) => {
      const trust = gatewayTrustFromEnv(BEHIND_PROXY);
      const request = requestFrom(trust, '172.18.0.5', {
        'X-Forwarded-For': `198.51.100.9, ${rightmost}`,
      });
      expect(clientAddressKey(request, trust)).toBe('172.18.0.5');
      expect(request.ip).toBe('172.18.0.5');
      expect(request.ips).toEqual([]);
    }
  );

  it('reports req.ips as client first, then the listed hops, like Express', () => {
    const trust = gatewayTrustFromEnv({
      ...BEHIND_PROXY,
      VELVET_WEB_TRUSTED_PROXIES: '198.51.100.0/24',
    });
    const request = requestFrom(trust, '172.18.0.5', {
      'X-Forwarded-For': '192.0.2.66, 203.0.113.7, 198.51.100.20, 198.51.100.21',
    });
    expect(request.ip).toBe('203.0.113.7');
    expect(request.ips).toEqual(['203.0.113.7', '198.51.100.20', '198.51.100.21']);
  });
});

describe('repeated forwarded header lines (round 1)', () => {
  it('reads the last line as the rightmost, over a raw socket', async () => {
    const net = await import('node:net');
    const app = applyGatewayTrust(express(), gatewayTrustFromEnv(BEHIND_PROXY));
    app.use(
      addressRateLimit({
        windowMs: 60_000,
        max: 5,
        trustedProxies: gatewayTrustFromEnv(BEHIND_PROXY),
      })
    );
    let seen = null;
    app.get('/echo', (req, res) => {
      seen = { ip: req.ip, protocol: req.protocol, host: req.host };
      res.sendStatus(204);
    });
    const origin = new URL(await listen(app));
    const raw = [
      'GET /echo HTTP/1.1',
      `Host: ${origin.host}`,
      'X-Forwarded-For: 203.0.113.66',
      'X-Forwarded-For: 198.51.100.7',
      'X-Forwarded-Proto: http',
      'X-Forwarded-Proto: https',
      'X-Forwarded-Host: evil.example',
      'X-Forwarded-Host: velvet.example',
      'Connection: close',
      '',
      '',
    ].join('\r\n');
    const reply = await new Promise((resolve, reject) => {
      const socket = net.connect(Number(origin.port), '127.0.0.1', () => socket.end(raw));
      let text = '';
      socket.on('data', (chunk) => (text += chunk));
      socket.on('end', () => resolve(text));
      socket.on('error', reject);
    });
    expect(reply).toMatch(/^HTTP\/1\.1 204/);
    expect(seen).toEqual({ ip: '198.51.100.7', protocol: 'https', host: 'velvet.example' });
  });
});

describe('same-origin under behind-proxy (round 1)', () => {
  it('never takes the host from X-Forwarded-Host', async () => {
    const { createCrossSiteRequestGuard } = await import('../cross-site-request-guard.js');
    const app = applyGatewayTrust(express(), gatewayTrustFromEnv(BEHIND_PROXY));
    app.use(
      createCrossSiteRequestGuard({ cookieName: 'velvet.sid', publicUrl: 'https://velvet.example' })
    );
    app.post('/change', (_req, res) => res.sendStatus(204));
    const origin = await listen(app);
    const post = (from, forwardedHost) =>
      fetch(`${origin}/change`, {
        method: 'POST',
        headers: {
          Cookie: 'velvet.sid=s',
          Origin: from,
          'X-Forwarded-Proto': 'https',
          'X-Forwarded-Host': forwardedHost,
        },
      }).then((response) => response.status);
    expect(await post('https://evil.example', 'evil.example')).toBe(403);
    expect(await post('https://velvet.example', 'evil.example')).toBe(204);
  });
});
