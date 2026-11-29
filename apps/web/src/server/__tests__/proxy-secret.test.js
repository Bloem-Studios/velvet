// @vitest-environment node
import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import { once } from 'node:events';
import http from 'node:http';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  applyGatewayTrust,
  clientAddressKey,
  describeGatewayTrust,
  gatewayTrustFromEnv,
  isTrustedProxy,
  publicPeerWarning,
  withoutForwardedHeaders,
} from '../client-address.js';
import logger from '../logger.js';
import { createNativeApiProxy } from '../native-api-proxy.js';
import { DEFAULT_PROXY_SECRET_HEADER, MIN_PROXY_SECRET_LENGTH } from '../proxy-secret.js';

// The reverse proxy proves its hop with a shared value in one request header, which it
// overwrites on every request. Forwarded client-address headers count only on a request carrying
// exactly that value (and, with a list and no behind-proxy, only from a listed peer); every other
// request is still served, keyed on its direct peer. The header never travels past Web's first
// middleware, and the value never reaches a log line.

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const SECRET = crypto.randomBytes(32).toString('hex');
const OTHER = crypto.randomBytes(32).toString('hex');
const SECRET_FILE = '/run/secrets/velvet-web-proxy';
const readSecretFile = (contents = `${SECRET}\n`) =>
  vi.fn((file) => {
    if (file !== SECRET_FILE) throw new Error('ENOENT');
    return Buffer.from(contents);
  });

const trustFrom = (env, contents) =>
  gatewayTrustFromEnv(
    { VELVET_WEB_PROXY_SECRET_FILE: SECRET_FILE, ...env },
    { readFile: readSecretFile(contents) }
  );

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

const listen = async (handler) => {
  const server = http.createServer(handler);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return server.address().port;
};

// What a route sees, as JSON: the client under the trust, and whether the hop header survived.
const echoApp = (trust) => {
  const app = applyGatewayTrust(express(), trust);
  app.get('/whoami', (req, res) => {
    res.json({
      ip: req.ip,
      protocol: req.protocol,
      hostname: req.hostname,
      key: clientAddressKey(req, trust),
      headerSeen: Object.keys(req.headers).filter((name) => name.includes('proxy-secret')),
      rawSeen: req.rawHeaders.filter((entry) => /proxy-secret/i.test(entry)).length,
      valueSeen: JSON.stringify(req.headers).includes(SECRET) || req.rawHeaders.includes(SECRET),
    });
  });
  return app;
};

// One request over a plain socket, so repeated and oddly cased header lines go out exactly as
// written. `lines` are raw header lines.
const rawGet = async (port, lines) => {
  const socket = net.connect(port, '127.0.0.1');
  await once(socket, 'connect');
  socket.write(
    ['GET /whoami HTTP/1.1', 'Host: web:3000', 'Connection: close', ...lines, '', ''].join('\r\n')
  );
  let text = '';
  socket.setEncoding('utf8');
  for await (const chunk of socket) text += chunk;
  return JSON.parse(text.slice(text.indexOf('\r\n\r\n') + 4));
};

const FORWARDED_LINES = [
  'X-Forwarded-For: 203.0.113.66, 198.51.100.7',
  'X-Forwarded-Proto: https',
  'X-Forwarded-Host: velvet.example',
];

const TRUSTED_RESULT = {
  ip: '198.51.100.7',
  protocol: 'https',
  hostname: 'velvet.example',
  key: '198.51.100.7',
};
const PEER_RESULT = { ip: '127.0.0.1', protocol: 'http', hostname: 'web', key: '127.0.0.1' };

describe('proxy hop settings', () => {
  it('reads the value from the file, trims it, and uses X-Velvet-Proxy-Secret by default', () => {
    const readFile = readSecretFile(`  ${SECRET}\n\n`);
    const trust = gatewayTrustFromEnv({ VELVET_WEB_PROXY_SECRET_FILE: SECRET_FILE }, { readFile });
    expect(readFile).toHaveBeenCalledWith(SECRET_FILE);
    expect(trust.proxySecret.header).toBe(DEFAULT_PROXY_SECRET_HEADER);
    expect(trust.behindProxy).toBe(false);
    expect(trust.rangeCount).toBe(0);
  });

  it('keeps the value out of the trust object and anything that prints it', () => {
    const trust = trustFrom({});
    expect(JSON.stringify(trust)).not.toContain(SECRET);
    expect(String(Object.values(trust.proxySecret))).not.toContain(SECRET);
  });

  it('accepts the value from VELVET_WEB_PROXY_SECRET and removes it from the environment', () => {
    const env = { VELVET_WEB_PROXY_SECRET: SECRET };
    expect(gatewayTrustFromEnv(env).proxySecret).not.toBeNull();
    expect(env).not.toHaveProperty('VELVET_WEB_PROXY_SECRET');
  });

  it('lowercases a configured header name', () => {
    expect(trustFrom({ VELVET_WEB_PROXY_SECRET_HEADER: 'X-Edge-Hop' }).proxySecret.header).toBe(
      'x-edge-hop'
    );
  });

  it('configures nothing new when none of the settings is set', () => {
    const trust = gatewayTrustFromEnv({});
    expect(trust.proxySecret).toBeNull();
    expect(describeGatewayTrust(trust)).toMatch(/no forwarded headers are trusted/);
  });

  const refusals = [
    ['both the value and the file', { VELVET_WEB_PROXY_SECRET: SECRET }, undefined, /only one/],
    [
      'a relative file path',
      { VELVET_WEB_PROXY_SECRET_FILE: 'secrets/hop' },
      undefined,
      /absolute/,
    ],
    [
      'an unreadable file',
      { VELVET_WEB_PROXY_SECRET_FILE: '/run/secrets/missing' },
      undefined,
      /cannot read/,
    ],
    ['an empty file', {}, ' \n', /empty/],
    [
      'a value of only whitespace',
      { VELVET_WEB_PROXY_SECRET_FILE: '', VELVET_WEB_PROXY_SECRET: '   ' },
      undefined,
      /only whitespace/,
    ],
    [
      'a file path of only whitespace',
      { VELVET_WEB_PROXY_SECRET_FILE: '  ' },
      undefined,
      /only whitespace/,
    ],
    ['an oversized file', {}, 'a1b2c3d4'.repeat(600), /4 KiB/],
    ['a short value', {}, 'a1b2c3d4e5f6', new RegExp(`at least ${MIN_PROXY_SECRET_LENGTH}`)],
    ['a value with a comma', {}, `${SECRET.slice(0, 40)},${SECRET.slice(40)}`, /no spaces/],
    ['a value with a space', {}, `${SECRET.slice(0, 40)} ${SECRET.slice(40)}`, /no spaces/],
    ['a repeated placeholder', {}, 'changeme'.repeat(5), /distinct/],
    [
      'a forwarded header name',
      { VELVET_WEB_PROXY_SECRET_HEADER: 'X-Forwarded-For' },
      undefined,
      /header name/,
    ],
    [
      'the Forwarded header',
      { VELVET_WEB_PROXY_SECRET_HEADER: 'forwarded' },
      undefined,
      /header name/,
    ],
    ['the Host header', { VELVET_WEB_PROXY_SECRET_HEADER: 'Host' }, undefined, /header name/],
    ['the Cookie header', { VELVET_WEB_PROXY_SECRET_HEADER: 'cookie' }, undefined, /header name/],
    [
      'a Velvet protocol header',
      { VELVET_WEB_PROXY_SECRET_HEADER: 'Velvet-Device-Source' },
      undefined,
      /header name/,
    ],
    [
      'a browser-set header',
      { VELVET_WEB_PROXY_SECRET_HEADER: 'Sec-Fetch-Site' },
      undefined,
      /header name/,
    ],
    [
      'a malformed header name',
      { VELVET_WEB_PROXY_SECRET_HEADER: 'x_hop value' },
      undefined,
      /header name/,
    ],
  ];

  it.each(refusals)('refuses %s, never repeating the value', (_name, env, contents, message) => {
    let thrown;
    try {
      trustFrom(env, contents);
    } catch (error) {
      thrown = error;
    }
    expect(thrown?.message).toMatch(message);
    expect(thrown.message).not.toContain(SECRET);
    if (contents?.trim()) expect(thrown.message).not.toContain(contents.trim());
  });

  it('refuses a header name without a value', () => {
    expect(() => gatewayTrustFromEnv({ VELVET_WEB_PROXY_SECRET_HEADER: 'X-Edge-Hop' })).toThrow(
      /VELVET_WEB_PROXY_SECRET_HEADER is set without the value/
    );
  });

  it('fails gateway startup on a short value with one structured line that omits it', () => {
    const weak = 'tooshort-1234';
    const result = spawnSync(process.execPath, ['src/server/server.js'], {
      cwd: webRoot,
      env: {
        PATH: process.env.PATH,
        HOME: process.env.HOME,
        NODE_ENV: 'test',
        PORT: '0',
        VELVET_WEB_PROXY_SECRET: weak,
      },
      encoding: 'utf8',
      timeout: 30_000,
    });
    expect(result.status).toBe(1);
    const output = result.stdout + result.stderr;
    expect(output).not.toContain(weak);
    const line = output
      .split('\n')
      .filter((text) => text.startsWith('{'))
      .map((text) => JSON.parse(text))
      .find((entry) => /VELVET_WEB_PROXY_SECRET/.test(entry.message));
    expect(line).toMatchObject({ level: 'error' });
    expect(line.message).toMatch(/Refusing to start/);
    expect(line.message).toMatch(/at least 32 characters/);
  });
});

describe('the trust decision with a proxy hop value', () => {
  it('trusts the forwarded headers on a request that carries the value', async () => {
    const port = await listen(echoApp(trustFrom({})));
    const result = await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`, ...FORWARDED_LINES]);
    expect(result).toMatchObject(TRUSTED_RESULT);
  });

  it('matches the header name case-insensitively, as HTTP does', async () => {
    const port = await listen(echoApp(trustFrom({})));
    const result = await rawGet(port, [`x-VELVET-proxy-SECRET: ${SECRET}`, ...FORWARDED_LINES]);
    expect(result).toMatchObject(TRUSTED_RESULT);
  });

  it.each([
    ['a wrong value', [`X-Velvet-Proxy-Secret: ${OTHER}`]],
    ['no value', []],
    ['an empty value', ['X-Velvet-Proxy-Secret: ']],
    ['the value in another case', [`X-Velvet-Proxy-Secret: ${SECRET.toUpperCase()}`]],
    ['a prefix of the value', [`X-Velvet-Proxy-Secret: ${SECRET.slice(0, -1)}`]],
    ['the value plus a suffix', [`X-Velvet-Proxy-Secret: ${SECRET}0`]],
    ['the value twice', [`X-Velvet-Proxy-Secret: ${SECRET}`, `X-Velvet-Proxy-Secret: ${SECRET}`]],
    [
      'a client guess the proxy appended to',
      [`X-Velvet-Proxy-Secret: ${OTHER}`, `x-velvet-proxy-secret: ${SECRET}`],
    ],
    ['the value as a list', [`X-Velvet-Proxy-Secret: ${SECRET}, ${SECRET}`]],
    ['the value under another name', [`X-Velvet-Proxy-Token: ${SECRET}`]],
  ])('serves %s as from the direct peer', async (_name, lines) => {
    const port = await listen(echoApp(trustFrom({})));
    const result = await rawGet(port, [...lines, ...FORWARDED_LINES]);
    expect(result).toMatchObject(PEER_RESULT);
  });

  it('keeps the answer for the whole request after the header is gone', async () => {
    const trust = trustFrom({});
    const app = applyGatewayTrust(express(), trust);
    app.get('/whoami', (req, res) => {
      const first = req.ip;
      res.json({ first, again: req.ip, key: clientAddressKey(req, trust), proto: req.protocol });
    });
    const port = await listen(app);
    expect(await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`, ...FORWARDED_LINES])).toEqual({
      first: '198.51.100.7',
      again: '198.51.100.7',
      key: '198.51.100.7',
      proto: 'https',
    });
  });

  it('uses a configured header name and ignores the default one', async () => {
    const port = await listen(echoApp(trustFrom({ VELVET_WEB_PROXY_SECRET_HEADER: 'X-Edge-Hop' })));
    const renamed = await rawGet(port, [`X-Edge-Hop: ${SECRET}`, ...FORWARDED_LINES]);
    expect(renamed).toMatchObject(TRUSTED_RESULT);
    // The renamed header is taken off the request too.
    expect(renamed.valueSeen).toBe(false);
    expect(
      await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`, ...FORWARDED_LINES])
    ).toMatchObject(PEER_RESULT);
  });

  it('behaves the same with VELVET_WEB_BEHIND_PROXY: the value still decides', async () => {
    const port = await listen(echoApp(trustFrom({ VELVET_WEB_BEHIND_PROXY: 'true' })));
    expect(
      await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`, ...FORWARDED_LINES])
    ).toMatchObject(TRUSTED_RESULT);
    expect(await rawGet(port, FORWARDED_LINES)).toMatchObject(PEER_RESULT);
  });
});

describe('a proxy hop value together with VELVET_WEB_TRUSTED_PROXIES', () => {
  // A request as Express sees it from any peer address (no socket needed).
  const requestFrom = (trust, peer, headers) => {
    const app = applyGatewayTrust(express(), trust);
    const request = Object.create(app.request);
    request.socket = { remoteAddress: peer, encrypted: false };
    request.connection = request.socket;
    request.headers = { host: 'web:3000', ...headers };
    return request;
  };
  const FORWARDED = { 'x-forwarded-for': '203.0.113.66, 198.51.100.7' };
  const WITH_VALUE = { ...FORWARDED, 'x-velvet-proxy-secret': SECRET };

  it('requires both the listed peer and the value without behind-proxy', () => {
    const trust = trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' });
    expect(clientAddressKey(requestFrom(trust, '10.20.0.5', WITH_VALUE), trust)).toBe(
      '198.51.100.7'
    );
    expect(clientAddressKey(requestFrom(trust, '10.20.0.5', FORWARDED), trust)).toBe('10.20.0.5');
    expect(clientAddressKey(requestFrom(trust, '10.30.0.5', WITH_VALUE), trust)).toBe('10.30.0.5');
    expect(requestFrom(trust, '10.30.0.5', WITH_VALUE).ip).toBe('10.30.0.5');
    expect(requestFrom(trust, '10.20.0.5', WITH_VALUE).ip).toBe('198.51.100.7');
  });

  it('still walks left past listed hops from a listed peer', () => {
    const trust = trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' });
    const request = requestFrom(trust, '10.20.0.5', {
      'x-forwarded-for': '198.51.100.7, 10.20.0.9',
      'x-velvet-proxy-secret': SECRET,
    });
    expect(clientAddressKey(request, trust)).toBe('198.51.100.7');
  });

  it('keeps the list as CDN hops with behind-proxy, from any peer carrying the value', () => {
    const trust = trustFrom({
      VELVET_WEB_BEHIND_PROXY: 'true',
      VELVET_WEB_TRUSTED_PROXIES: '192.0.2.0/24',
    });
    const headers = {
      'x-forwarded-for': '198.51.100.7, 192.0.2.10',
      'x-velvet-proxy-secret': SECRET,
    };
    expect(clientAddressKey(requestFrom(trust, '172.30.0.4', headers), trust)).toBe('198.51.100.7');
    const noValue = { 'x-forwarded-for': '198.51.100.7, 192.0.2.10' };
    expect(clientAddressKey(requestFrom(trust, '172.30.0.4', noValue), trust)).toBe('172.30.0.4');
  });

  it('answers isTrustedProxy for the address part only', () => {
    expect(
      isTrustedProxy(trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' }), '10.20.0.5')
    ).toBe(true);
    expect(
      isTrustedProxy(trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' }), '10.30.0.5')
    ).toBe(false);
    expect(isTrustedProxy(trustFrom({}), '10.30.0.5')).toBe(true);
  });

  it('names each combination at startup, without the value', () => {
    const lines = [
      describeGatewayTrust(trustFrom({})),
      describeGatewayTrust(trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' })),
      describeGatewayTrust(
        trustFrom({ VELVET_WEB_BEHIND_PROXY: 'true', VELVET_WEB_TRUSTED_PROXIES: '192.0.2.0/24' })
      ),
    ];
    expect(lines[0]).toMatch(/from any direct peer\. The client is the rightmost/);
    expect(lines[1]).toMatch(/only from 1 listed range \(VELVET_WEB_TRUSTED_PROXIES\)/);
    expect(lines[2]).toMatch(/1 listed range walked as CDN hops/);
    for (const line of lines) {
      expect(line).toContain('(header X-Velvet-Proxy-Secret,');
      expect(line).not.toContain(SECRET);
    }
  });

  it('does not warn about public peers: without the value they cannot speak for a client', () => {
    const warn = vi.fn();
    const trust = trustFrom({ VELVET_WEB_BEHIND_PROXY: 'true' });
    publicPeerWarning(trust, warn).observe({ socket: { remoteAddress: '203.0.113.9' } });
    expect(warn).not.toHaveBeenCalled();
  });
});

describe('the hop header never leaves the gateway', () => {
  it.each([
    ['with the value, trusted', () => trustFrom({}), [`X-Velvet-Proxy-Secret: ${SECRET}`]],
    ['with a wrong value', () => trustFrom({}), [`X-Velvet-Proxy-Secret: ${OTHER}`]],
    [
      'repeated',
      () => trustFrom({}),
      [`X-Velvet-Proxy-Secret: ${SECRET}`, `X-Velvet-Proxy-Secret: ${OTHER}`],
    ],
    [
      'with no value configured',
      () => gatewayTrustFromEnv({}),
      [`X-Velvet-Proxy-Secret: ${SECRET}`],
    ],
    [
      'in behind-proxy mode without a value',
      () => gatewayTrustFromEnv({ VELVET_WEB_BEHIND_PROXY: 'true' }),
      [`X-Velvet-Proxy-Secret: ${SECRET}`],
    ],
  ])('is gone from headers and rawHeaders before any route (%s)', async (_name, trust, lines) => {
    const port = await listen(echoApp(trust()));
    expect(await rawGet(port, lines)).toMatchObject({
      headerSeen: [],
      rawSeen: 0,
      valueSeen: false,
    });
  });

  it('is gone from headersDistinct too, which still lists every other header', async () => {
    const app = applyGatewayTrust(express(), trustFrom({}));
    app.get('/whoami', (req, res) => {
      const distinct = req.headersDistinct;
      res.json({
        names: Object.keys(distinct).sort(),
        forwarded: distinct['x-forwarded-for'],
        valueSeen: JSON.stringify(distinct).includes(SECRET),
      });
    });
    const port = await listen(app);
    const seen = await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`, ...FORWARDED_LINES]);
    expect(seen.names).not.toContain('x-velvet-proxy-secret');
    expect(seen.names).toEqual(expect.arrayContaining(['host', 'connection', 'x-forwarded-for']));
    expect(seen.forwarded).toEqual([expect.any(String)]);
    expect(seen.valueSeen).toBe(false);
  });

  it('is gone from a request that bypasses Express once its client is keyed (upgrades)', () => {
    const trust = trustFrom({});
    const request = {
      socket: { remoteAddress: '127.0.0.1' },
      headers: { 'x-forwarded-for': '198.51.100.7', 'x-velvet-proxy-secret': SECRET },
      rawHeaders: ['X-Forwarded-For', '198.51.100.7', 'X-Velvet-Proxy-Secret', SECRET],
    };
    expect(clientAddressKey(request, trust)).toBe('198.51.100.7');
    expect(request.headers).not.toHaveProperty('x-velvet-proxy-secret');
    expect(request.rawHeaders).toEqual(['X-Forwarded-For', '198.51.100.7']);
    // The same request keyed again keeps its answer.
    expect(clientAddressKey(request, trust)).toBe('198.51.100.7');
  });

  it('is never sent on to Velvet Server by the native API proxy', async () => {
    let seen;
    const upstream = await listen((req, res) => {
      seen = { headers: req.headers, raw: req.rawHeaders };
      res.setHeader('content-type', 'application/json');
      res.end('{}');
    });
    const trust = trustFrom({});
    const app = applyGatewayTrust(express(), trust);
    app.use(createNativeApiProxy({ origin: `http://127.0.0.1:${upstream}` }));
    const port = await listen(app);
    const response = await fetch(`http://127.0.0.1:${port}/api/v1/libraries`, {
      headers: { 'Velvet-API-Version': 'v1', 'X-Velvet-Proxy-Secret': SECRET },
    });
    expect(response.status).toBe(200);
    expect(seen.headers).not.toHaveProperty('x-velvet-proxy-secret');
    expect(seen.raw.join('\n')).not.toContain(SECRET);
  });

  it('is dropped by withoutForwardedHeaders, under the default and configured names', () => {
    trustFrom({ VELVET_WEB_PROXY_SECRET_HEADER: 'X-Edge-Hop' });
    expect(
      withoutForwardedHeaders({
        accept: 'application/json',
        'x-velvet-proxy-secret': SECRET,
        'X-Edge-Hop': SECRET,
        'x-forwarded-for': '198.51.100.7',
      })
    ).toEqual({ accept: 'application/json' });
  });
});

describe('the value never reaches log output', () => {
  const captureConsole = () => {
    const lines = [];
    const spies = ['log', 'error', 'warn'].map((method) =>
      vi.spyOn(console, method).mockImplementation((...args) => lines.push(args.join(' ')))
    );
    return { lines, restore: () => spies.forEach((spy) => spy.mockRestore()) };
  };

  it('logs the startup lines unchanged by redaction, and requests without the value', async () => {
    const previous = process.env.LOG_LEVEL;
    process.env.LOG_LEVEL = 'debug';
    const output = captureConsole();
    try {
      const trusts = [
        trustFrom({}),
        trustFrom({ VELVET_WEB_TRUSTED_PROXIES: '10.20.0.0/16' }),
        trustFrom({ VELVET_WEB_BEHIND_PROXY: 'true', VELVET_WEB_TRUSTED_PROXIES: '192.0.2.0/24' }),
      ];
      for (const trust of trusts) logger.notice(describeGatewayTrust(trust));
      const logged = output.lines.map((line) => JSON.parse(line).message);
      expect(logged).toEqual(trusts.map(describeGatewayTrust));

      const trust = trusts[0];
      const app = applyGatewayTrust(express(), trust);
      app.use(logger.middleware);
      app.get('/whoami', (req, res) => {
        logger.debug('request seen', { headers: req.headers, raw: req.rawHeaders });
        res.json({ ok: true });
      });
      app.get('/boom', () => {
        throw new Error('boom');
      });
      app.use((error, req, res, _next) => {
        logger.error('request failed', { error, headers: req.headers });
        res.status(500).json({ error: 'failed' });
      });
      const port = await listen(app);
      await rawGet(port, [`X-Velvet-Proxy-Secret: ${SECRET}`]);
      const failed = await fetch(`http://127.0.0.1:${port}/boom`, {
        headers: { 'X-Velvet-Proxy-Secret': SECRET },
      });
      expect(await failed.text()).not.toContain(SECRET);
      await new Promise((resolve) => setImmediate(resolve));
      expect(output.lines.length).toBeGreaterThan(3);
      expect(output.lines.join('\n')).not.toContain(SECRET);
    } finally {
      output.restore();
      if (previous === undefined) delete process.env.LOG_LEVEL;
      else process.env.LOG_LEVEL = previous;
    }
  });

  it('logs each refusal unchanged by redaction', () => {
    const output = captureConsole();
    try {
      const messages = [];
      for (const [env, contents] of [
        [{ VELVET_WEB_PROXY_SECRET: SECRET }, undefined],
        [{}, 'a1b2c3d4e5f6'],
        [{}, ' '],
        [{ VELVET_WEB_PROXY_SECRET_HEADER: 'cookie' }, undefined],
      ]) {
        try {
          trustFrom(env, contents);
        } catch (error) {
          messages.push(error.message);
          logger.error(error.message);
        }
      }
      expect(() => gatewayTrustFromEnv({ VELVET_WEB_PROXY_SECRET_HEADER: 'x-hop' })).toThrow();
      try {
        gatewayTrustFromEnv({ VELVET_WEB_PROXY_SECRET_HEADER: 'x-hop' });
      } catch (error) {
        messages.push(error.message);
        logger.error(error.message);
      }
      expect(messages).toHaveLength(5);
      expect(output.lines.map((line) => JSON.parse(line).message)).toEqual(messages);
    } finally {
      output.restore();
    }
  });
});
