// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  FAKE_OWNER_ACCOUNT,
  FAKE_PROTOCOL_SERVICE_TOKEN,
  createFakeCoreDeviceCredentials,
} from '../../../test/fakeCoreDeviceCredentials.js';

const libraryId = '11111111-1111-4111-8111-111111111111';
const sceneId = '22222222-2222-4222-8222-222222222222';
const renditionId = '66666666-6666-4666-8666-666666666666';

const jsonResponse = (body, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

const canonicalScene = {
  id: sceneId,
  library: { id: libraryId, name: 'Movies' },
  title: 'Canonical scene',
  createdAt: '2026-01-02T03:04:05Z',
  updatedAt: '2026-01-02T03:04:05Z',
  editions: [
    {
      id: 'edition-1',
      name: 'Main',
      position: 0,
      presentations: [
        {
          id: 'presentation-1',
          position: 0,
          kind: 'flat',
          projection: 'rectilinear',
          stereoLayout: 'mono',
          renditions: [
            {
              id: renditionId,
              position: 0,
              container: 'mp4',
              videoCodec: 'h264',
              audioCodec: 'aac',
              width: 1920,
              height: 1080,
              durationMs: 90000,
              blob: { id: 'blob-1', size: 1234 },
              seekAssets: [],
              timedActions: [],
            },
          ],
        },
      ],
    },
  ],
  externalAliases: [],
  artworkState: 'none',
};

const velvetServer = vi.fn(async (url, init = {}) => {
  const { pathname } = new URL(String(url));
  if (pathname === `/api/v1/libraries/${libraryId}/scenes`) {
    return jsonResponse({
      items: [{ id: sceneId, libraryId, title: canonicalScene.title, artworkState: 'none' }],
      total: 1,
      targets: [],
      nextCursor: null,
    });
  }
  if (pathname === `/api/v1/scenes/${sceneId}`) return jsonResponse(canonicalScene);
  if (pathname.startsWith(`/api/v1/scenes/${sceneId}/relationships/`)) {
    return jsonResponse({ items: [] });
  }
  if (pathname.startsWith(`/api/v1/scenes/${sceneId}/markers`)) return jsonResponse({ items: [] });
  if (pathname === `/api/v1/scenes/${sceneId}/playback-plans` && init.method === 'POST') {
    return jsonResponse({
      sceneId,
      rendition: { id: renditionId },
      intent: 'direct',
      sessionId: '77777777-7777-4777-8777-777777777771',
      masterManifestUrl: '/api/v1/playback-sessions/s/master.m3u8',
      reasonCodes: [],
      fallbacks: [],
    });
  }
  throw new Error(`unexpected Velvet request ${init.method || 'GET'} ${pathname}`);
});

describe('Jellyfin/Emby media player credentials end to end', () => {
  let server;
  let origin;
  let core;
  let tokenStore;
  let userData;
  let originalFetch;
  let jellyfinRoutes;

  beforeEach(async () => {
    vi.resetModules();
    originalFetch = globalThis.fetch;
    velvetServer.mockClear();
    origin = null;
    // The catalog captures `fetch` at import time: install the Velvet fake first. Requests to
    // this test's own listener still use the real fetch.
    globalThis.fetch = (url, init) =>
      origin && String(url).startsWith(origin) ? originalFetch(url, init) : velvetServer(url, init);

    // Same module graph as the router so its import-time storage facades see this store.
    const { configureServerStorage } = await import('../../../server/storage-boundary.js');
    // Velvet Server verifies the credentials; the gateway keeps none.
    core = createFakeCoreDeviceCredentials();
    tokenStore = core.verifier;
    const keyValues = new Map();
    configureServerStorage({
      keyValueStore: {
        get: async (key) => keyValues.get(key) ?? null,
        set: async (key, value) => (keyValues.set(key, value), true),
      },
    });

    jellyfinRoutes = await import('./jellyfin-routes.js');
    const { default: router, configureJellyfinUserData } = jellyfinRoutes;
    // The gateway injects its resolved auth mode and storage; no process.env reads.
    jellyfinRoutes.configureJellyfinUpstream({
      baseUrl: 'http://velvet-server:8080',
      catalogToken: 'catalog-secret',
      protocolServiceToken: FAKE_PROTOCOL_SERVICE_TOKEN,
      libraryId,
      downloadsEnabled: false,
    });
    jellyfinRoutes.configureJellyfinIdentity({
      authMode: { authDisabled: false, startupError: null, warning: null },
      deviceTokenStore: tokenStore,
    });
    userData = {
      getFavoriteSceneIds: vi.fn(async () => new Set()),
      getFavoriteScenes: vi.fn(async () => []),
      addFavoriteScene: vi.fn(async () => true),
      removeFavoriteScene: vi.fn(async () => true),
      getContinueWatching: vi.fn(() => []),
      getPlaybackProgress: vi.fn(() => null),
      updatePlaybackProgress: vi.fn(() => true),
    };
    configureJellyfinUserData(userData);

    const app = express();
    app.use('/jellyfin', router);
    server = http.createServer(app);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  });

  afterEach(async () => {
    globalThis.fetch = originalFetch;
    const { configureServerStorage } = await import('../../../server/storage-boundary.js');
    configureServerStorage();
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  const call = async (path, { method = 'GET', headers = {}, body } = {}) => {
    const response = await fetch(`${origin}/jellyfin${path}`, {
      method,
      headers: {
        Accept: 'application/json',
        ...(body ? { 'Content-Type': 'application/json' } : {}),
        ...headers,
      },
      body: body ? JSON.stringify(body) : undefined,
    });
    const text = await response.text();
    return { status: response.status, body: text ? JSON.parse(text) : null };
  };

  it('logs in with username + code, plays as the owner, and is cut off on revocation', async () => {
    const device = core.create({ username: 'velvet-k7m2qp' });

    const rejected = await call('/Users/AuthenticateByName', {
      method: 'POST',
      body: { Username: 'velvet-k7m2qp', Pw: 'wrong-code-0000' },
    });
    expect(rejected.status).toBe(401);

    const login = await call('/Users/AuthenticateByName', {
      method: 'POST',
      headers: {
        'X-Emby-Authorization':
          'MediaBrowser Client="Infuse", Device="Apple TV", DeviceId="atv-1", Version="8.0"',
      },
      body: { Username: 'Velvet-K7M2QP', Pw: device.code },
    });
    expect(login.status).toBe(200);
    expect(login.body.User.Id).toBe(device.userId);
    const accessToken = login.body.AccessToken;
    expect(accessToken).toBe(`Velvet-K7M2QP:${device.code}`);

    const mediaBrowser = {
      Authorization: `MediaBrowser Client="Infuse", Device="Apple TV", DeviceId="atv-1", Version="8.0", Token="${accessToken}"`,
    };
    const embyToken = { 'X-Emby-Token': accessToken };

    const me = await call('/Users/Me', { headers: mediaBrowser });
    expect(me).toMatchObject({ status: 200, body: { Id: device.userId } });

    const items = await call(`/Users/${device.userId}/Items?Limit=20`, { headers: embyToken });
    expect(items.status).toBe(200);
    expect(items.body.Items[0]).toMatchObject({ Id: sceneId, Name: 'Canonical scene' });

    const playbackInfo = await call(`/Items/${sceneId}/PlaybackInfo`, {
      method: 'POST',
      headers: embyToken,
      body: {},
    });
    expect(playbackInfo.status).toBe(200);
    const streamUrl = JSON.stringify(playbackInfo.body);
    expect(streamUrl).toContain('playSessionId=');
    expect(streamUrl).not.toContain(device.code);
    expect(streamUrl).not.toContain('protocol-secret');
    // The playback plan runs as the owner: the player's credential rides with the protocol
    // service token, and Core verifies both.
    const plan = velvetServer.mock.calls.find(([url]) =>
      String(url).endsWith(`/api/v1/scenes/${sceneId}/playback-plans`)
    );
    expect(plan[1].headers).toMatchObject({
      Authorization: `Bearer ${FAKE_PROTOCOL_SERVICE_TOKEN}`,
      'Velvet-Device-Credential': Buffer.from(accessToken).toString('base64'),
      'Velvet-Device-Protocol': 'jellyfin',
    });

    const progress = await call('/Sessions/Playing/Progress', {
      method: 'POST',
      headers: embyToken,
      body: { ItemId: sceneId, PositionTicks: 300_000_000, RunTimeTicks: 900_000_000 },
    });
    expect(progress.status).toBe(204);
    expect(userData.updatePlaybackProgress).toHaveBeenCalled();
    expect(userData.updatePlaybackProgress.mock.calls[0][0]).toBe(device.userId);

    core.revoke(device.id);

    for (const headers of [mediaBrowser, embyToken]) {
      const afterRevoke = await call('/Users/Me', { headers });
      expect(afterRevoke).toMatchObject({ status: 401, body: { error: 'Unauthorized' } });
    }
    expect((await call(`/Users/${device.userId}/Items`, { headers: embyToken })).status).toBe(401);
  });

  it('names the owner on the scene reads that are opens, and nobody on hydration reads', async () => {
    const device = core.create({ username: 'velvet-k7m2qp' });
    const headers = { 'X-Emby-Token': `velvet-k7m2qp:${device.code}` };
    // The scene reads (GET /api/v1/scenes/{id}) one Jellyfin request makes, by acting account.
    const sceneReads = async (request) => {
      velvetServer.mockClear();
      expect((await request()).status).toBeLessThan(500);
      return velvetServer.mock.calls
        .filter(
          ([url, init = {}]) =>
            new URL(String(url)).pathname === `/api/v1/scenes/${sceneId}` &&
            (init.method || 'GET') === 'GET'
        )
        .map(([, init]) => init.headers['Velvet-Acting-Account'] ?? null);
    };
    // Opens: the item's details and its PlaybackInfo, each read for the owner's full digest.
    expect(await sceneReads(() => call(`/Items/${sceneId}`, { headers }))).toEqual([
      FAKE_OWNER_ACCOUNT,
    ]);
    expect(
      await sceneReads(() =>
        call(`/Items/${sceneId}/PlaybackInfo`, { method: 'POST', headers, body: {} })
      )
    ).toEqual([FAKE_OWNER_ACCOUNT]);
    // Hydration: an image read names nobody, so Core does not count it as an open.
    const image = await sceneReads(() => call(`/Items/${sceneId}/Images/Primary`, { headers }));
    expect(image.length).toBeGreaterThan(0);
    expect(image.every((value) => value === null)).toBe(true);
  });

  it('never accepts DeoVR credentials for Jellyfin requests', async () => {
    const deovr = core.create({ deviceName: 'DeoVR', purpose: 'deovr' });

    const login = await call('/Users/AuthenticateByName', {
      method: 'POST',
      body: { Username: deovr.username, Pw: deovr.code },
    });
    expect(login.status).toBe(401);
    expect(
      (await call('/Users/Me', { headers: { 'X-Emby-Token': `${deovr.username}:${deovr.code}` } }))
        .status
    ).toBe(401);
    expect(core.calls.at(-1).headers['Velvet-Device-Protocol']).toBe('jellyfin');
  });

  it('fails closed with 503 when Velvet Server cannot verify credentials', async () => {
    const device = core.create();
    core.setUnavailable(true);

    const me = await call('/Users/Me', {
      headers: { 'X-Emby-Token': `${device.username}:${device.code}` },
    });
    expect(me.status).toBe(503);
    const login = await call('/Users/AuthenticateByName', {
      method: 'POST',
      body: { Username: device.username, Pw: device.code },
    });
    expect(login.status).toBe(503);
  });

  it('answers 429 when Velvet Server throttles the player', async () => {
    const { createCoreDeviceCredentials } =
      await import('../../../server/core-device-credentials.js');
    jellyfinRoutes.configureJellyfinIdentity({
      authMode: { authDisabled: false, startupError: null, warning: null },
      deviceTokenStore: createCoreDeviceCredentials({
        baseUrl: 'http://velvet-server:8080',
        serviceToken: FAKE_PROTOCOL_SERVICE_TOKEN,
        fetchImpl: async () =>
          new Response('{}', { status: 429, headers: { 'retry-after': '90' } }),
      }),
    });
    const response = await fetch(`${origin}/jellyfin/Users/Me`, {
      headers: { 'X-Emby-Token': 'velvet-k7m2qp:abcd-efgh-jkmn' },
    });
    expect(response.status).toBe(429);
    expect(response.headers.get('retry-after')).toBe('90');
  });

  it('fails closed until the gateway injects its resolved auth mode', async () => {
    const device = core.create();
    const headers = { 'X-Emby-Token': `${device.username}:${device.code}` };

    jellyfinRoutes.configureJellyfinIdentity();
    expect((await call('/Users/Me', { headers })).status).toBe(503);
    expect(
      (
        await call('/Users/AuthenticateByName', {
          method: 'POST',
          body: { Username: device.username, Pw: device.code },
        })
      ).status
    ).toBe(503);

    // A refused auth mode (VITE_DISABLE_AUTH in production) never becomes the development user.
    expect(
      jellyfinRoutes.configureJellyfinIdentity({
        authMode: { authDisabled: true, startupError: 'Refusing to start', warning: null },
        deviceTokenStore: tokenStore,
      })
    ).toBe(false);
    expect((await call('/Users/Me')).status).toBe(503);
    expect(
      (
        await call('/Users/AuthenticateByName', {
          method: 'POST',
          body: { Username: 'anyone', Pw: 'anything' },
        })
      ).status
    ).toBe(503);
  });

  it('answers 429 after repeated invalid header credentials, even for a valid token', async () => {
    const device = core.create();

    for (let attempt = 0; attempt < 20; attempt += 1) {
      const rejected = await call('/Users/Me', {
        headers: { 'X-Emby-Token': `guess${attempt}:wrong-code-0000` },
      });
      expect(rejected.status).toBe(401);
    }

    const response = await fetch(`${origin}/jellyfin/Users/Me`, {
      headers: { 'X-Emby-Token': `${device.username}:${device.code}` },
    });
    expect(response.status).toBe(429);
    expect(Number(response.headers.get('retry-after'))).toBeGreaterThan(0);
    expect(await response.json()).toMatchObject({ error: 'TooManyRequests' });
    // Requests without a credential are not throttled.
    expect((await call('/Users/Me')).status).toBe(401);
  });

  it.each(['/web', '/web/', '/web/index.html'])(
    'redirects the Jellyfin web UI path %s to the Velvet login',
    async (path) => {
      const response = await fetch(`${origin}/jellyfin${path}`, { redirect: 'manual' });
      expect(response.status).toBe(302);
      expect(response.headers.get('location')).toBe('/jellyfin-login');
    }
  );

  // Express 4 rejected extra dots after the format (they reached the 501 fallback) and matched
  // against the encoded path, so %2E and %2F stayed inside the format segment.
  it.each(['GET', 'HEAD'])(
    'matches %s /Videos/:id/stream.:format as Express 4 did',
    async (method) => {
      const status = async (path) =>
        (await fetch(`${origin}/jellyfin${path}`, { method, redirect: 'manual' })).status;

      // Matched stream routes require a device credential.
      expect(await status('/Videos/123/stream.mp4')).toBe(401);
      expect(await status('/Videos/123/stream.mp4/')).toBe(401);
      expect(await status('/videos/123/STREAM.mp4')).toBe(401);
      expect(await status('/Videos/123/stream.mp4%2Eextra')).toBe(401);
      expect(await status('/Videos/123/stream.mp4%2Fextra')).toBe(401);
      // Unmatched paths fall through to the unimplemented fallback.
      expect(await status('/Videos/123/stream.mp4.extra')).toBe(501);
      expect(await status('/Videos/123/stream.mp4.extra/')).toBe(501);
      expect(await status('/Videos/123/stream.')).toBe(501);
    }
  );

  it('consumes one extra slash after the mount path, as Express 4 did', async () => {
    const response = (path) => fetch(`${origin}/jellyfin${path}`, { redirect: 'manual' });

    expect((await response('//web/')).status).toBe(302);
    expect((await response('//web')).status).toBe(302);
    expect((await response('//System/Info/Public')).status).toBe(200);
    expect((await response('//')).status).not.toBe(501);
    // Only the slash at the mount boundary is consumed.
    expect((await response('///web/')).status).toBe(501);
    expect((await response('/System//Info/Public')).status).toBe(501);
  });

  it('does not treat a repeated root slash as Jellyfin server discovery', async () => {
    const { createJellyfinRootDispatcher } =
      await import('../../../server/jellyfin-root-routing.js');
    const rootApp = express();
    rootApp.use(createJellyfinRootDispatcher({ enabled: true, router: jellyfinRoutes.default }));
    rootApp.use((_req, res) => res.status(404).json({ handler: 'spa' }));
    const rootServer = http.createServer(rootApp);
    rootServer.listen(0, '127.0.0.1');
    await once(rootServer, 'listening');
    const rootOrigin = `http://127.0.0.1:${rootServer.address().port}`;
    try {
      const headers = { 'X-Emby-Token': 'not-a-token', Accept: 'application/json' };
      expect(
        (await originalFetch(`${rootOrigin}/`, { headers, redirect: 'manual' })).status
      ).not.toBe(501);
      expect((await originalFetch(`${rootOrigin}//`, { headers, redirect: 'manual' })).status).toBe(
        501
      );
      expect(
        (await originalFetch(`${rootOrigin}//System/Info/Public`, { headers, redirect: 'manual' }))
          .status
      ).toBe(501);
    } finally {
      rootServer.closeAllConnections();
      await new Promise((resolve) => rootServer.close(resolve));
    }
  });

  it('requires credentials for catalog reads', async () => {
    expect((await call('/Users/Me')).status).toBe(401);
    expect((await call('/System/Info/Public')).status).toBe(200);
  });
});
