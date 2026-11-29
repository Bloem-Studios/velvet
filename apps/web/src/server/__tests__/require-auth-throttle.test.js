// @vitest-environment node
import fs from 'node:fs';
import vm from 'node:vm';
import express from 'express';
import { describe, expect, it } from 'vitest';

import { createDeviceCredentialThrottle } from '../device-credential-throttle.js';
import { createDeviceIdentity } from '../device-identity.js';

const serverSource = fs.readFileSync(new URL('../server.js', import.meta.url), 'utf8');

// Execute the real inline requireAuth guard without initializing unrelated server services.
function requireAuthWith(deviceIdentity) {
  const start = serverSource.indexOf('const requireAuth =');
  const end = serverSource.indexOf('// Unified auth user accessor', start);
  expect(start).toBeGreaterThan(-1);
  expect(end).toBeGreaterThan(start);
  return vm.runInNewContext(`${serverSource.slice(start, end)}\nrequireAuth`, { deviceIdentity });
}

describe('requireAuth device credential throttling', () => {
  it('answers 429 with Retry-After after repeated invalid header credentials', async () => {
    const tokenStore = {
      validateUsernameCode: async (username) =>
        username === 'owner' ? { userId: 'user-1', tokenId: 'token-1', deviceName: 'TV' } : null,
    };
    const app = express();
    app.get(
      '/api/protected',
      requireAuthWith(
        createDeviceIdentity({
          tokenStore,
          throttle: createDeviceCredentialThrottle({ maxFailuresPerIp: 2 }),
        })
      ),
      (req, res) => res.json({ userId: req.user.id })
    );
    const server = await new Promise((resolve) => {
      const listener = app.listen(0, '127.0.0.1', () => resolve(listener));
    });
    const url = `http://127.0.0.1:${server.address().port}/api/protected`;
    try {
      const withToken = (token) => fetch(url, { headers: { 'X-Emby-Token': token } });
      expect((await withToken('owner:good')).status).toBe(200);
      expect((await withToken('intruder:bad')).status).toBe(401);
      expect((await withToken('intruder:worse')).status).toBe(401);

      const throttled = await withToken('owner:good');
      expect(throttled.status).toBe(429);
      expect(Number(throttled.headers.get('retry-after'))).toBeGreaterThan(0);
      expect(await throttled.json()).toEqual({
        error: 'Too many authentication attempts, please try again later',
        code: 'device_auth_throttled',
      });
    } finally {
      await new Promise((resolve) => server.close(resolve));
    }
  });
});
