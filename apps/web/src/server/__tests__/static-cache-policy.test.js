// @vitest-environment node
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { once } from 'node:events';

import express from 'express';
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

import {
  createDistStaticHandler,
  createSpaFallbackHandler,
  staticCacheControl,
} from '../static-cache-policy.js';

const IMMUTABLE = 'public, max-age=31536000, immutable';

describe('static file cache policy', () => {
  // Vite's default output is assets/[name]-[hash].[ext] with an 8-character base64url hash.
  it.each([
    '/assets/App-BqD3OtW4.js',
    '/assets/index-Cx_9-aZk.css',
    '/assets/Settings-CaFYYwpn.js',
    '/assets/velvet-logo-D2a_c4Ef.svg',
    '/assets/haptics-worker-AbCdEf12.woff2',
  ])('caches Vite content-hashed asset %s for a year', (assetPath) => {
    expect(staticCacheControl(assetPath)).toBe(IMMUTABLE);
  });

  it('asks the browser to revalidate the SPA shell every time', () => {
    expect(staticCacheControl('/index.html')).toBe('no-cache');
  });

  it('leaves unversioned files to revalidate', () => {
    expect(staticCacheControl('/velvet-entry.js')).toBeNull();
    expect(staticCacheControl('/velvet-logo.svg')).toBeNull();
    expect(staticCacheControl('/assets/')).toBeNull();
  });
});

describe('dist static serving', () => {
  let distPath;
  const servers = [];

  beforeAll(() => {
    distPath = fs.mkdtempSync(path.join(os.tmpdir(), 'velvet-dist-'));
    fs.mkdirSync(path.join(distPath, 'assets'));
    fs.writeFileSync(path.join(distPath, 'assets', 'App-BqD3OtW4.js'), 'export {};\n');
    fs.writeFileSync(path.join(distPath, 'velvet-entry.js'), 'void 0;\n');
    fs.writeFileSync(path.join(distPath, 'index.html'), '<!doctype html><title>Velvet</title>\n');
  });

  afterAll(() => {
    fs.rmSync(distPath, { recursive: true, force: true });
  });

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

  const start = async () => {
    const app = express();
    app.use(createDistStaticHandler(distPath));
    app.get('/{*splat}', createSpaFallbackHandler(distPath));
    const server = http.createServer(app);
    servers.push(server);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const base = `http://127.0.0.1:${server.address().port}`;
    return (requestPath) => fetch(`${base}${requestPath}`);
  };

  it('serves Vite hashed assets with the immutable policy', async () => {
    const get = await start();
    const response = await get('/assets/App-BqD3OtW4.js');
    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe(IMMUTABLE);
  });

  it('serves the SPA shell with no-cache for client routes and direct requests', async () => {
    const get = await start();
    for (const requestPath of ['/', '/scenes', '/index.html']) {
      const response = await get(requestPath);
      expect(response.status).toBe(200);
      expect(await response.text()).toContain('<title>Velvet</title>');
      expect(response.headers.get('cache-control')).toBe('no-cache');
    }
  });

  it('keeps unhashed public files on revalidation', async () => {
    const get = await start();
    const response = await get('/velvet-entry.js');
    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).not.toContain('immutable');
  });

  it('never caches a 404 for a missing hashed asset', async () => {
    const get = await start();
    const response = await get('/assets/Missing-AAAAAAAA.js');
    expect(response.status).toBe(404);
    expect(response.headers.get('cache-control')).toBe('no-store');
  });
});
