// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createDeviceIdentity } from '../../../server/device-identity.js';
import {
  FAKE_CORE_ORIGIN,
  FAKE_PROTOCOL_SERVICE_TOKEN,
  createFakeCoreDeviceCredentials,
} from '../../../test/fakeCoreDeviceCredentials.js';
import { createDeoVRMediaGrants, createDeoVRRouter } from './deovr-protocol-routes.js';
import { createImmersivePlaybackGateway } from './immersive-playback.js';

const sceneId = '22222222-2222-4222-8222-222222222222';
const artwork = '/api/v1/libraries/lib/generated-assets/art/content';
const scene = {
  id: sceneId,
  title: 'VR Scene',
  artworkState: 'ready',
  artworkUrl: artwork,
  editions: [
    {
      id: 'edition-1',
      presentations: [
        {
          id: 'presentation-1',
          projection: 'equirectangular_180',
          stereoLayout: 'side_by_side',
          eyeOrder: 'left_first',
          renditions: [
            {
              id: '44444444-4444-4444-8444-444444444444',
              container: 'mp4',
              videoCodec: 'hevc',
              width: 3840,
              height: 2160,
              durationMs: 60_000,
              availability: [{ available: true }],
              seekAssets: [{ type: 'seek_video', status: 'ready', url: '' }],
              timedActions: [{ assetId: 'a', axis: 'stroke', status: 'playable', enabled: true }],
            },
          ],
        },
      ],
    },
  ],
};

// The real Core client with its production cache, the real immersive playback gateway and the
// DeoVR adapter, against a Core double that checks the player's credential on every owner call.
describe('DeoVR media after Core revokes the player (production cache)', () => {
  let server;
  let origin;
  let core;
  let device;

  beforeEach(async () => {
    core = createFakeCoreDeviceCredentials({ cacheTtlMs: 10_000 });
    device = core.create({ username: 'velvet-k7m2qp', deviceName: 'Quest', purpose: 'deovr' });
    const catalog = {
      getLibraryId: vi.fn(async () => 'lib'),
      getSceneDetails: vi.fn(async (id) => ({
        scene: id === sceneId ? scene : null,
        summary: {},
        markers: [],
      })),
      fetchResource: vi.fn(async () => new Response('catalog-token artwork', { status: 200 })),
    };
    const app = express();
    app.use(
      '/deovr',
      createDeoVRRouter({
        catalog,
        playback: createImmersivePlaybackGateway({
          baseUrl: FAKE_CORE_ORIGIN,
          token: FAKE_PROTOCOL_SERVICE_TOKEN,
          protocolBase: (req) => `/deovr/m/${req.deovrMediaGrant}`,
          fetchImpl: core.fetchImpl,
        }),
        identity: createDeviceIdentity({ tokenStore: core.verifier }),
        grants: createDeoVRMediaGrants({ secret: 'deovr-grant-secret-0123456789abcdef' }),
        publicUrl: 'https://velvet.example',
        logger: { error: vi.fn() },
        loginRateLimiter: (_req, _res, next) => next(),
      })
    );
    server = http.createServer(app);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  });

  afterEach(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  const local = (url) => `${origin}${String(url).replace('https://velvet.example', '')}`;
  const get = (url) => fetch(local(url));

  it('stops the stream, its segments, its script and its artwork on the next call', async () => {
    const credential = encodeURIComponent(`${device.username}:${device.code}`);
    const video = await (await get(`/deovr/video/${sceneId}?token=${credential}`)).json();
    const hls = video.encodings.find((encoding) => encoding.name === 'hls');
    const streamUrl = hls.videoSources[0].url;
    const grant = new URL(streamUrl).pathname.split('/')[3];

    const manifest = await get(streamUrl);
    expect(manifest.status).toBe(200);
    const segmentPath = (await manifest.text())
      .split('\n')
      .find((line) => line.includes('/Playback/'));
    expect(segmentPath).toContain(`/deovr/m/${grant}/Playback/session-1/resources/segment-1`);
    expect((await get(segmentPath)).status).toBe(200);
    // A script has a grant of its own (an HLS grant opens only its rung and segments).
    const scriptUrl = video.fleshlight[0].url;
    expect((await get(`/deovr/m/${grant}/funscript/${sceneId}`)).status).toBe(404);
    expect((await get(scriptUrl)).status).toBe(200);
    expect((await get(video.thumbnailUrl)).status).toBe(200);
    // Every one of those went to Core as the owner, artwork included.
    expect(core.ownerCalls.map((call) => call.path)).toEqual(
      expect.arrayContaining([
        `/api/v1/scenes/${sceneId}/playback-plans`,
        '/api/v1/playback-sessions/session-1/master.m3u8',
        '/api/v1/playback-sessions/session-1/resources/segment-1',
        '/api/v1/playback-sessions/session-1',
        '/api/v1/playback-sessions/session-1/resources/script-1',
        artwork,
      ])
    );
    expect(
      core.ownerCalls.every((call) => call.headers['Velvet-Device-Class'] === 'protocol')
    ).toBe(true);

    core.revoke(device.id);
    const verificationsBefore = core.calls.filter((call) =>
      call.path.endsWith('/device-credentials/current')
    ).length;

    // The gateway still holds the verification in its 10-second cache; Core refuses the owner's
    // calls anyway, so nothing more plays.
    expect((await get(streamUrl)).status).not.toBe(200);
    expect((await get(segmentPath)).status).not.toBe(200);
    expect((await get(scriptUrl)).status).not.toBe(200);
    expect((await get(video.thumbnailUrl)).status).not.toBe(200);
    expect(
      core.calls.filter((call) => call.path.endsWith('/device-credentials/current')).length
    ).toBe(verificationsBefore);
  });
});
