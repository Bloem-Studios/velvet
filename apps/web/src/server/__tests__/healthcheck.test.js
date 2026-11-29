// @vitest-environment node
import { spawn } from 'node:child_process';
import http from 'node:http';
import { once } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { afterEach, describe, expect, it } from 'vitest';

import { healthcheckUrl } from '../healthcheck.js';

// The container healthcheck follows Web's listen address (HOST), so binding only the
// proxy-facing interface keeps the container healthy.

const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../healthcheck.js');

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

describe('healthcheckUrl', () => {
  it.each([
    [{}, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '' }, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '  ' }, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '0.0.0.0' }, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '::' }, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '[::]' }, 'http://127.0.0.1:3000/healthz'],
    [{ HOST: '10.20.30.40' }, 'http://10.20.30.40:3000/healthz'],
    [{ HOST: '172.18.0.5', PORT: '8080' }, 'http://172.18.0.5:8080/healthz'],
    [{ HOST: 'fd00::5' }, 'http://[fd00::5]:3000/healthz'],
    [{ HOST: '[fd00::5]' }, 'http://[fd00::5]:3000/healthz'],
    [{ HOST: 'localhost', PORT: ' 4000 ' }, 'http://localhost:4000/healthz'],
  ])('checks %j at %s', (env, url) => {
    expect(healthcheckUrl(env)).toBe(url);
  });
});

// Asynchronous, so the server in this process can answer while the script runs.
const run = (env, entry = script) =>
  new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [entry], {
      env: { PATH: process.env.PATH, ...env },
      stdio: 'ignore',
    });
    child.once('error', reject);
    child.once('exit', (status) => resolve({ status }));
  });

describe('the healthcheck script', () => {
  it('passes against Web listening on its configured address', async () => {
    const server = http.createServer((req, res) => {
      res.statusCode = req.url === '/healthz' ? 200 : 404;
      res.end();
    });
    servers.push(server);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const result = await run({ HOST: '127.0.0.1', PORT: String(server.address().port) });
    expect(result.status).toBe(0);
  });

  it('fails when healthz answers an error', async () => {
    const server = http.createServer((_req, res) => {
      res.statusCode = 503;
      res.end();
    });
    servers.push(server);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    expect((await run({ HOST: '127.0.0.1', PORT: String(server.address().port) })).status).toBe(1);
  });

  it('fails when nothing listens', async () => {
    const server = http.createServer();
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const port = server.address().port;
    await new Promise((resolve) => server.close(resolve));
    expect((await run({ HOST: '127.0.0.1', PORT: String(port) })).status).toBe(1);
  });

  it('still runs the check when started through a symlink', async () => {
    const server = http.createServer();
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const port = server.address().port;
    await new Promise((resolve) => server.close(resolve));
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'velvet-healthcheck-'));
    try {
      const link = path.join(dir, 'healthcheck.js');
      fs.symlinkSync(script, link);
      expect((await run({ HOST: '127.0.0.1', PORT: String(port) }, link)).status).toBe(1);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});
