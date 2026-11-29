// @vitest-environment node
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { once } from 'node:events';

import express from 'express';
import { afterAll, afterEach, describe, expect, it, vi } from 'vitest';

import {
  CUSTOM_LOGO_CONTENT_SECURITY_POLICY,
  CUSTOM_LOGO_MAX_BYTES,
  CUSTOM_LOGO_ROUTE,
  createCustomLogoRoute,
  loadCustomLogo,
} from '../custom-logo.js';

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
const png = (size = 64) => {
  const buffer = Buffer.alloc(size);
  PNG_SIGNATURE.copy(buffer);
  return buffer;
};
const webp = () =>
  Buffer.concat([
    Buffer.from('RIFF'),
    Buffer.from([0x24, 0, 0, 0]),
    Buffer.from('WEBPVP8 '),
    Buffer.alloc(24),
  ]);
const SVG =
  '<?xml version="1.0" encoding="UTF-8"?>\n<!-- Example Media -->\n' +
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
  '<rect width="10" height="10" fill="#A8322A"/></svg>\n';

const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'velvet-custom-logo-'));
let fileCounter = 0;
const writeLogo = (name, contents) => {
  fileCounter += 1;
  const dir = path.join(tempDir, String(fileCounter));
  fs.mkdirSync(dir);
  const filePath = path.join(dir, name);
  fs.writeFileSync(filePath, contents);
  return filePath;
};

afterAll(() => {
  fs.rmSync(tempDir, { recursive: true, force: true });
});

const load = (configuredPath) => {
  const logError = vi.fn();
  return { logo: loadCustomLogo(configuredPath, { logError }), logError };
};

describe('loadCustomLogo', () => {
  it('stays disabled without logging when VELVET_CUSTOM_LOGO is unset or blank', () => {
    for (const value of [undefined, '', '   ']) {
      const { logo, logError } = load(value);
      expect(logo).toBeNull();
      expect(logError).not.toHaveBeenCalled();
    }
  });

  it.each([
    ['PNG', 'logo.png', () => png(), 'image/png'],
    ['WebP', 'logo.webp', () => webp(), 'image/webp'],
    ['SVG', 'logo.svg', () => SVG, 'image/svg+xml'],
  ])('accepts a %s logo', (_label, name, contents, contentType) => {
    const { logo, logError } = load(writeLogo(name, contents()));
    expect(logError).not.toHaveBeenCalled();
    expect(logo?.contentType).toBe(contentType);
  });

  it('determines the type from the file content, not the extension', () => {
    expect(load(writeLogo('logo.png', SVG)).logo?.contentType).toBe('image/svg+xml');
  });

  it('accepts a logo of exactly 512 KiB', () => {
    const { logo } = load(writeLogo('logo.png', png(CUSTOM_LOGO_MAX_BYTES)));
    expect(logo?.buffer.length).toBe(CUSTOM_LOGO_MAX_BYTES);
  });

  it('versions the logo by its content hash', () => {
    const { logo } = load(writeLogo('logo.svg', SVG));
    const digest = crypto.createHash('sha256').update(SVG).digest('hex');
    expect(logo?.etag).toBe(`"${digest}"`);
    expect(logo?.version).toBe(digest.slice(0, 16));
  });

  it.each([
    ['an https URL', () => 'https://cdn.example.com/logo.png', /URLs are not accepted/],
    ['an http URL', () => 'http://cdn.example.com/logo.png', /URLs are not accepted/],
    ['a relative path', () => 'branding/logo.png', /path must be absolute/],
    ['a missing file', () => path.join(tempDir, 'missing.png'), /cannot be read/],
    ['a directory', () => tempDir, /not a regular file/],
    ['an empty file', () => writeLogo('logo.png', Buffer.alloc(0)), /file is empty/],
    [
      'a file over 512 KiB',
      () => writeLogo('logo.png', png(CUSTOM_LOGO_MAX_BYTES + 1)),
      /exceeds 512 KiB/,
    ],
    [
      'a GIF',
      () => writeLogo('logo.gif', Buffer.from('GIF89a\x01\x00\x01\x00', 'latin1')),
      /not a PNG, SVG, or WebP/,
    ],
    [
      'HTML named .svg',
      () => writeLogo('logo.svg', '<html><script>alert(1)</script></html>'),
      /not a PNG, SVG, or WebP/,
    ],
    [
      'an SVG with a DOCTYPE',
      () =>
        writeLogo(
          'logo.svg',
          '<!DOCTYPE svg [<!ENTITY a "a">]><svg xmlns="http://www.w3.org/2000/svg"/>'
        ),
      /not a PNG, SVG, or WebP/,
    ],
    [
      'an svg root without the SVG namespace',
      () => writeLogo('logo.svg', '<svg viewBox="0 0 1 1"></svg>'),
      /not a PNG, SVG, or WebP/,
    ],
    [
      'invalid UTF-8 named .svg',
      () => writeLogo('logo.svg', Buffer.from([0x3c, 0x73, 0x76, 0x67, 0xff, 0xfe])),
      /not a PNG, SVG, or WebP/,
    ],
  ])('rejects %s, logs once, and disables the logo', (_label, configuredPath, reason) => {
    const { logo, logError } = load(configuredPath());
    expect(logo).toBeNull();
    expect(logError).toHaveBeenCalledTimes(1);
    expect(logError.mock.calls[0][0]).toMatch(/^VELVET_CUSTOM_LOGO ignored: /);
    expect(logError.mock.calls[0][0]).toMatch(reason);
  });
});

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

const start = async (logo) => {
  const app = express();
  app.get(CUSTOM_LOGO_ROUTE, createCustomLogoRoute(logo));
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const origin = `http://127.0.0.1:${server.address().port}`;
  return (pathAndQuery, init) => fetch(`${origin}${pathAndQuery}`, init);
};

describe('custom logo route', () => {
  it('answers 404 when no valid logo is configured', async () => {
    const get = await start(null);
    const response = await get(CUSTOM_LOGO_ROUTE);
    expect(response.status).toBe(404);
    expect(response.headers.get('cache-control')).toBe('no-store');
  });

  it('serves the configured PNG with its content type, length, ETag, and nosniff', async () => {
    const bytes = png(128);
    const logo = loadCustomLogo(writeLogo('logo.png', bytes));
    const get = await start(logo);
    const response = await get(CUSTOM_LOGO_ROUTE);
    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toBe('image/png');
    expect(response.headers.get('content-length')).toBe('128');
    expect(response.headers.get('etag')).toBe(logo.etag);
    expect(response.headers.get('x-content-type-options')).toBe('nosniff');
    expect(Buffer.from(await response.arrayBuffer()).equals(bytes)).toBe(true);
  });

  it('serves SVG under a policy that blocks scripts and every subresource', async () => {
    const get = await start(loadCustomLogo(writeLogo('logo.svg', SVG)));
    const response = await get(CUSTOM_LOGO_ROUTE);
    expect(response.headers.get('content-type')).toBe('image/svg+xml');
    expect(CUSTOM_LOGO_CONTENT_SECURITY_POLICY).toBe(
      "default-src 'none'; style-src 'unsafe-inline'; sandbox"
    );
    expect(response.headers.get('content-security-policy')).toBe(
      CUSTOM_LOGO_CONTENT_SECURITY_POLICY
    );
    expect(response.headers.get('x-content-type-options')).toBe('nosniff');
    expect(await response.text()).toBe(SVG);
  });

  it('caches only the current versioned URL for a long time', async () => {
    const logo = loadCustomLogo(writeLogo('logo.svg', SVG));
    const get = await start(logo);
    const current = await get(`${CUSTOM_LOGO_ROUTE}?v=${logo.version}`);
    const stale = await get(`${CUSTOM_LOGO_ROUTE}?v=0000000000000000`);
    const unversioned = await get(CUSTOM_LOGO_ROUTE);
    expect(current.headers.get('cache-control')).toBe('public, max-age=31536000, immutable');
    expect(stale.headers.get('cache-control')).toBe('no-cache');
    expect(unversioned.headers.get('cache-control')).toBe('no-cache');
  });

  it('answers 304 when the browser already holds the current logo', async () => {
    const logo = loadCustomLogo(writeLogo('logo.png', png()));
    const get = await start(logo);
    const response = await get(CUSTOM_LOGO_ROUTE, { headers: { 'If-None-Match': logo.etag } });
    expect(response.status).toBe(304);
  });

  it('takes the file only from configuration, never from the request', async () => {
    const bytes = png(96);
    const get = await start(loadCustomLogo(writeLogo('logo.png', bytes)));
    const withQuery = await get(`${CUSTOM_LOGO_ROUTE}?path=/etc/passwd&file=../../etc/passwd`);
    expect(withQuery.status).toBe(200);
    expect(Buffer.from(await withQuery.arrayBuffer()).equals(bytes)).toBe(true);
    expect((await get(`${CUSTOM_LOGO_ROUTE}/..%2F..%2Fetc%2Fpasswd`)).status).toBe(404);
    expect((await get('/branding/other.png')).status).toBe(404);
  });

  it('answers HEAD with headers and no body', async () => {
    const get = await start(loadCustomLogo(writeLogo('logo.webp', webp())));
    const response = await get(CUSTOM_LOGO_ROUTE, { method: 'HEAD' });
    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toBe('image/webp');
    expect((await response.arrayBuffer()).byteLength).toBe(0);
  });
});
