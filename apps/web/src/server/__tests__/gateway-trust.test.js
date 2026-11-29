// @vitest-environment node
import fs from 'node:fs';
import http from 'node:http';
import { once } from 'node:events';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import express from 'express';
import session from 'express-session';
import { afterEach, describe, expect, it } from 'vitest';

import { sessionCookieClearOptions } from '../browser-session.js';
import {
  applyGatewayTrust,
  parseTrustedProxies,
  retiredTrustProxyWarning,
  withoutForwardedHeaders,
} from '../client-address.js';

// One trust policy for every forwarded header. Only a peer listed in
// VELVET_WEB_TRUSTED_PROXIES may speak for the client, and then only its own (rightmost) protocol
// and host count. An empty list trusts nothing: socket address, socket protocol, Host header.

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

const listen = async (app) => {
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return `http://127.0.0.1:${server.address().port}`;
};

// What Express reports for a request under the gateway's trust policy.
const startEcho = async (trustedProxies) => {
  const app = applyGatewayTrust(express(), parseTrustedProxies(trustedProxies));
  app.get('/echo', (req, res) =>
    res.json({
      ip: req.ip,
      protocol: req.protocol,
      secure: req.secure,
      host: req.host,
      hostname: req.hostname,
    })
  );
  const origin = await listen(app);
  return (headers = {}) => fetch(`${origin}/echo`, { headers }).then((response) => response.json());
};

const FORGED = {
  'X-Forwarded-For': '203.0.113.66',
  'X-Forwarded-Proto': 'https',
  'X-Forwarded-Host': 'evil.example',
};

describe('applyGatewayTrust', () => {
  it('trusts no forwarded header with an empty list (the fail-safe default)', async () => {
    const echo = await startEcho('');
    const seen = await echo(FORGED);
    expect(seen).toMatchObject({ ip: '127.0.0.1', protocol: 'http', secure: false });
    expect(seen.host).toMatch(/^127\.0\.0\.1:\d+$/);
    expect(seen.hostname).toBe('127.0.0.1');
  });

  it('ignores the forwarded headers of a peer that is not listed', async () => {
    const echo = await startEcho('10.0.0.5, 198.51.100.0/24');
    expect(await echo(FORGED)).toMatchObject({ ip: '127.0.0.1', protocol: 'http', secure: false });
  });

  it("takes the listed proxy's own (rightmost) protocol and host, never a forged prefix", async () => {
    const echo = await startEcho('127.0.0.1');
    expect(
      await echo({
        'X-Forwarded-For': '203.0.113.7',
        'X-Forwarded-Proto': 'http, https',
        'X-Forwarded-Host': 'evil.example, velvet.example',
      })
    ).toEqual({
      ip: '203.0.113.7',
      protocol: 'https',
      secure: true,
      host: 'velvet.example',
      hostname: 'velvet.example',
    });
    // A forged https in front of the proxy's own http does not count.
    expect(await echo({ 'X-Forwarded-Proto': 'https, http' })).toMatchObject({
      protocol: 'http',
      secure: false,
    });
  });

  it('keys the client behind a CDN and the proxy, as the rate limits do', async () => {
    const echo = await startEcho('127.0.0.1, 198.51.100.0/24');
    expect(
      await echo({ 'X-Forwarded-For': '203.0.113.66, 203.0.113.7, 198.51.100.20' })
    ).toMatchObject({ ip: '203.0.113.7' });
  });

  it('falls back to the socket protocol and Host for unusable forwarded values', async () => {
    const echo = await startEcho('127.0.0.1');
    const seen = await echo({ 'X-Forwarded-Proto': 'javascript', 'X-Forwarded-Host': ' ' });
    expect(seen).toMatchObject({ protocol: 'http', secure: false });
    expect(seen.host).toMatch(/^127\.0\.0\.1:\d+$/);
  });
});

describe('the session cookie under the trust policy', () => {
  // express-session as server.js configures it (secure 'auto', no `proxy` override), so the
  // cookie's Secure flag is req.secure, the same value logout clears it with.
  const startSession = async (trustedProxies) => {
    const app = applyGatewayTrust(express(), parseTrustedProxies(trustedProxies));
    app.use(
      session({
        secret: 'gateway-trust-test-secret-0123456789',
        resave: false,
        saveUninitialized: true,
        name: 'velvet.sid',
        cookie: { httpOnly: true, sameSite: 'lax', secure: 'auto' },
      })
    );
    app.get('/login', (req, res) => {
      req.session.user = 'viewer';
      res.json({ clearSecure: sessionCookieClearOptions(req).secure });
    });
    const origin = await listen(app);
    return async (headers) => {
      const response = await fetch(`${origin}/login`, { headers });
      return {
        cookie: response.headers.get('set-cookie') || '',
        clearSecure: (await response.json()).clearSecure,
      };
    };
  };

  it('never marks the cookie Secure because an untrusted peer claims https', async () => {
    const login = await startSession('');
    const { cookie, clearSecure } = await login({ 'X-Forwarded-Proto': 'https' });
    expect(cookie).toContain('velvet.sid=');
    expect(cookie).not.toMatch(/;\s*Secure/i);
    expect(clearSecure).toBe(false);
  });

  it('marks it Secure behind a listed proxy that reports https, and logout matches', async () => {
    const login = await startSession('127.0.0.1');
    const { cookie, clearSecure } = await login({ 'X-Forwarded-Proto': 'https' });
    expect(cookie).toMatch(/;\s*Secure/i);
    expect(clearSecure).toBe(true);
  });
});

describe('server.js trust wiring', () => {
  const source = fs.readFileSync(path.resolve(__dirname, '../server.js'), 'utf8');

  it('applies the one trust policy and never a hop count', () => {
    expect(source).toContain('applyGatewayTrust(');
    expect(source).not.toMatch(/app\.set\(\s*['"]trust proxy['"]/);
    expect(source).not.toContain('parseTrustProxyHops');
  });

  it('lets express-session follow req.secure instead of reading X-Forwarded-Proto itself', () => {
    const start = source.indexOf('sessionMiddleware = session({');
    const block = source.slice(start, source.indexOf('});', start));
    expect(block).toContain("secure: 'auto'");
    expect(block).not.toMatch(/\bproxy\s*:/);
  });

  it('reports the retired hop-count setting at startup', () => {
    expect(source).toContain('retiredTrustProxyWarning(process.env)');
  });
});

describe('the retired VELVET_WEB_TRUST_PROXY setting', () => {
  it('names the setting and its replacement, never its value', () => {
    const warning = retiredTrustProxyWarning({ VELVET_WEB_TRUST_PROXY: '7' });
    expect(warning).toContain('VELVET_WEB_TRUST_PROXY');
    expect(warning).toContain('VELVET_WEB_TRUSTED_PROXIES');
    expect(warning).not.toContain('7');
    expect(retiredTrustProxyWarning({})).toBeNull();
    expect(retiredTrustProxyWarning({ VELVET_WEB_TRUST_PROXY: ' ' })).toBeNull();
  });
});

// Code that copies a whole header bag goes through this one helper, so
// client-supplied forwarded headers never travel on (trust-policy-guard.node.test.js).
describe('withoutForwardedHeaders', () => {
  it('drops every X-Forwarded-* header and Forwarded, in any case, and keeps the rest', () => {
    expect(
      withoutForwardedHeaders({
        accept: 'application/json',
        'x-forwarded-for': '203.0.113.7',
        'X-Forwarded-Proto': 'https',
        'x-forwarded-host': 'evil.example',
        'x-forwarded-user': 'admin',
        forwarded: 'for=spoofed',
        'x-real-ip': '203.0.113.8',
      })
    ).toEqual({ accept: 'application/json', 'x-real-ip': '203.0.113.8' });
  });

  it('returns a copy, and an empty one for no headers', () => {
    const headers = { accept: '*/*' };
    const copy = withoutForwardedHeaders(headers);
    expect(copy).toEqual(headers);
    expect(copy).not.toBe(headers);
    expect(withoutForwardedHeaders(undefined)).toEqual({});
    expect(withoutForwardedHeaders(null)).toEqual({});
  });
});
