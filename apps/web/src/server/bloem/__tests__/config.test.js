// @vitest-environment node
import fs from 'node:fs';
import vm from 'node:vm';
import express from 'express';
import { describe, expect, it } from 'vitest';

import { createDeviceCredentialThrottle } from '../../device-credential-throttle.js';
import { createDeviceIdentity } from '../../device-identity.js';
import { createBloemConfigRouter, parseMovieLibraryIds } from '../config.js';

const serverSource = fs.readFileSync(new URL('../../server.js', import.meta.url), 'utf8');

// Execute the real inline requireAuth guard without initializing unrelated server services.
function requireAuthWith(deviceIdentity) {
  const start = serverSource.indexOf('const requireAuth =');
  const end = serverSource.indexOf('// Unified auth user accessor', start);
  expect(start).toBeGreaterThan(-1);
  expect(end).toBeGreaterThan(start);
  return vm.runInNewContext(`${serverSource.slice(start, end)}\nrequireAuth`, { deviceIdentity });
}

const realRequireAuth = () =>
  requireAuthWith(
    createDeviceIdentity({
      tokenStore: {
        validateUsernameCode: async (username) =>
          username === 'owner' ? { userId: 'user-1', tokenId: 'token-1', deviceName: 'TV' } : null,
      },
      throttle: createDeviceCredentialThrottle({ maxFailuresPerIp: 50 }),
    })
  );

async function withServer(env, run) {
  const app = express();
  app.use('/api/bloem/config', createBloemConfigRouter({ requireAuth: realRequireAuth(), env }));
  const server = await new Promise((resolve) => {
    const listener = app.listen(0, '127.0.0.1', () => resolve(listener));
  });
  const url = `http://127.0.0.1:${server.address().port}/api/bloem/config`;
  try {
    await run(url);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

const signedIn = { headers: { 'X-Emby-Token': 'owner:good' } };
const MOVIES = '00000000-0000-4000-8000-000000000001';
const OTHER = 'ABCDEF01-0000-4000-8000-00000000000A';

describe('GET /api/bloem/config', () => {
  it('test_parses_env_ids_and_drops_invalid', async () => {
    expect(parseMovieLibraryIds(undefined)).toEqual([]);
    expect(parseMovieLibraryIds('')).toEqual([]);
    expect(parseMovieLibraryIds(' , ,')).toEqual([]);

    const env = {
      BLOEM_MOVIE_LIBRARY_IDS: ` ${MOVIES} , not-a-uuid,,${OTHER},${MOVIES.slice(1)} `,
    };
    await withServer(env, async (url) => {
      const response = await fetch(url, signedIn);
      expect(response.status).toBe(200);
      expect(await response.json()).toEqual({
        movieLibraryIds: [MOVIES, OTHER.toLowerCase()],
        vrLibraryIds: [],
      });
    });
    await withServer({}, async (url) => {
      const response = await fetch(url, signedIn);
      expect(await response.json()).toEqual({ movieLibraryIds: [], vrLibraryIds: [] });
    });
  });

  it('test_config_returns_vr_library_ids', async () => {
    const env = {
      BLOEM_MOVIE_LIBRARY_IDS: MOVIES,
      // Parsed like the movie ids: trimmed, lowercased, invalid entries and repeats dropped.
      BLOEM_VR_LIBRARY_IDS: ` ${OTHER}, nope ,${OTHER.toLowerCase()}`,
    };
    await withServer(env, async (url) => {
      const response = await fetch(url, signedIn);
      expect(response.status).toBe(200);
      expect(response.headers.get('cache-control')).toBe('no-store');
      expect(await response.json()).toEqual({
        movieLibraryIds: [MOVIES],
        vrLibraryIds: [OTHER.toLowerCase()],
      });
    });
  });

  it('test_requires_auth', async () => {
    await withServer({ BLOEM_MOVIE_LIBRARY_IDS: MOVIES }, async (url) => {
      const anonymous = await fetch(url);
      expect(anonymous.status).toBe(401);
      expect(JSON.stringify(await anonymous.json())).not.toContain(MOVIES);
    });
  });
});
