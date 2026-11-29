// @vitest-environment node
import fs from 'node:fs';
import vm from 'node:vm';
import express from 'express';
import { describe, expect, it, vi } from 'vitest';
import {
  createDeviceIdentity,
  resolveRequestUser,
  resolveRequestUserId,
} from '../device-identity.js';
import { createBrowserGatewayRoutes } from '../velvet-gateway-routes.js';
import { createVelvetServerGateway, isVelvetAdministrator } from '../velvet-server-gateway.js';

const serverSource = fs.readFileSync(new URL('../server.js', import.meta.url), 'utf8');

// Execute the actual inline guards without initializing unrelated server services.
function browserGuards() {
  const authStart = serverSource.indexOf('const requireAuth =');
  const authEnd = serverSource.indexOf('// Unified auth user accessor', authStart);
  const adminStart = serverSource.indexOf('const getAuthUserId =');
  const adminEnd = serverSource.indexOf('const browserOnlyDataTypes =', adminStart);
  expect(authStart).toBeGreaterThan(-1);
  expect(authEnd).toBeGreaterThan(authStart);
  expect(adminStart).toBeGreaterThan(-1);
  expect(adminEnd).toBeGreaterThan(adminStart);
  return [
    vm.runInNewContext(`${serverSource.slice(authStart, authEnd)}\nrequireAuth`, {
      deviceIdentity: createDeviceIdentity({ authDisabled: false }),
    }),
    vm.runInNewContext(`${serverSource.slice(adminStart, adminEnd)}\nrequireAdmin`, {
      AUTH_DISABLED: false,
      resolveRequestUser,
      resolveRequestUserId,
      isVelvetAdministrator,
    }),
  ];
}

describe('browser media-processing administration boundary', () => {
  it('lets a signed-in viewer read scene markers while keeping marker edits administrator-only', async () => {
    const upstream = vi.fn(
      async () =>
        new Response(JSON.stringify({ items: [] }), {
          headers: { 'content-type': 'application/json' },
        })
    );
    const app = express();
    app.use((req, _res, next) => {
      req.session = {
        user: { id: 'person', roles: ['user'] },
        tokens: { access_token: 'session-credential' },
      };
      next();
    });
    const [requireAuth, requireAdmin] = browserGuards();
    app.use(
      createBrowserGatewayRoutes({
        requireAuth,
        requireAdmin,
        admission: (_req, _res, next) => next(),
        gateway: createVelvetServerGateway({
          origin: 'http://server.invalid',
          fetchImpl: upstream,
        }),
      })
    );
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));
    try {
      const url = `http://127.0.0.1:${server.address().port}/api/v1/scenes/scene-1/markers`;
      const read = await fetch(url);
      expect(read.status).toBe(200);
      expect(upstream).toHaveBeenCalledTimes(1);
      expect(upstream.mock.calls[0][0].headers.get('authorization')).toBe(
        'Bearer session-credential'
      );
      upstream.mockClear();
      const write = await fetch(url, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ title: 'Chapter', startMs: 1000 }),
      });
      expect(write.status).toBe(403);
      expect(upstream).not.toHaveBeenCalled();
    } finally {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    }
  });

  it.each([
    ['GET', 'processing'],
    ['POST', 'processing/inspections/blob-1/retry'],
    ['GET', 'files'],
  ])('%s %s requires an administrator session before calling Server', async (method, path) => {
    const upstream = vi.fn(
      async () =>
        new Response(JSON.stringify({ ok: true }), {
          headers: { 'content-type': 'application/json' },
        })
    );
    const app = express();
    let session;
    app.use((req, _res, next) => {
      req.session = session;
      next();
    });
    const [requireAuth, requireAdmin] = browserGuards();
    app.use(
      createBrowserGatewayRoutes({
        requireAuth,
        requireAdmin,
        admission: (_req, _res, next) => next(),
        gateway: createVelvetServerGateway({
          origin: 'http://server.invalid',
          serviceToken: 'must-not-elevate',
          fetchImpl: upstream,
        }),
      })
    );
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));
    try {
      for (const [roles, status] of [
        [null, 401],
        [['user'], 403],
        [['admin'], 200],
      ]) {
        upstream.mockClear();
        session = roles
          ? { user: { id: 'person', roles }, tokens: { access_token: 'session-credential' } }
          : {};
        const response = await fetch(
          `http://127.0.0.1:${server.address().port}/api/v1/libraries/library-1/${path}`,
          {
            method,
            headers: { authorization: 'Bearer caller-supplied-admin-token' },
          }
        );
        expect(response.status).toBe(status);
        await response.arrayBuffer();
        if (status === 200) {
          expect(upstream).toHaveBeenCalledTimes(1);
          expect(upstream.mock.calls[0][0].headers.get('authorization')).toBe(
            'Bearer session-credential'
          );
        } else {
          expect(upstream).not.toHaveBeenCalled();
        }
      }
    } finally {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    }
  });
});
