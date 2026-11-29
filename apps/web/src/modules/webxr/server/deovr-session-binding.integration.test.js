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

const sceneA = '22222222-2222-4222-8222-222222222222';
const sceneB = '33333333-3333-4333-8333-333333333333';
const sceneOf = (id) => ({
  id,
  title: `Scene ${id.slice(0, 1)}`,
  editions: [
    {
      id: `edition-${id}`,
      presentations: [
        {
          id: `presentation-${id}`,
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
              bitrate: 40_000_000,
              durationMs: 60_000,
              availability: [{ available: true }],
              seekAssets: [],
              timedActions: [],
            },
          ],
        },
      ],
    },
  ],
});

// A session handle is bound to the grant that created it. The real
// immersive playback gateway and DeoVR adapter, against a Core double that checks the player's
// credential and starts a new session for every plan.
describe('DeoVR session handles are bound to their grant', () => {
  let server;
  let origin;
  let core;
  let device;
  let plans;

  beforeEach(async () => {
    core = createFakeCoreDeviceCredentials();
    device = core.create({ username: 'velvet-k7m2qp', deviceName: 'Quest', purpose: 'deovr' });
    plans = [];
    const fetchImpl = async (url, init = {}) => {
      const upstream = await core.fetchImpl(url, init);
      const path = new URL(String(url)).pathname;
      if (!upstream.ok) return upstream;
      if (/\/playback-plans$/.test(path)) {
        plans.push(path);
        const sessionId = `session-${plans.length}`;
        return new Response(
          JSON.stringify({
            sessionId,
            masterManifestUrl: `/api/v1/playback-sessions/${sessionId}/master.m3u8`,
          }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        );
      }
      const master = path.match(/\/playback-sessions\/([^/]+)\/master\.m3u8$/);
      if (master) {
        return new Response(`#EXTM3U\n/api/v1/playback-sessions/${master[1]}/resources/seg\n`, {
          status: 200,
          headers: { 'content-type': 'application/vnd.apple.mpegurl' },
        });
      }
      return upstream;
    };
    const catalog = {
      getLibraryId: vi.fn(async () => 'lib'),
      getSceneDetails: vi.fn(async (id) => ({
        scene: [sceneA, sceneB].includes(id) ? sceneOf(id) : null,
        summary: {},
        markers: [],
      })),
      fetchResource: vi.fn(async () => new Response('art', { status: 200 })),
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
          fetchImpl,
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
  const credential = () => encodeURIComponent(`${device.username}:${device.code}`);
  const rungsOf = async (sceneId) => {
    const video = await (await get(`/deovr/video/${sceneId}?token=${credential()}`)).json();
    return video.encodings.find((encoding) => encoding.name === 'hls').videoSources;
  };
  // The segment URL of a rung's playlist, carrying its session handle.
  const segmentOf = async (rungUrl) => {
    const manifest = await get(rungUrl);
    expect(manifest.status).toBe(200);
    return (await manifest.text()).split('\n').find((line) => line.includes('/Playback/'));
  };
  const handleOf = (segment) => new URL(segment, origin).searchParams.get('playSessionId');
  const grantOf = (url) => new URL(url, origin).pathname.split('/')[3];

  it("refuses a smaller rung's grant with a larger rung's session handle", async () => {
    const [large, , small] = await rungsOf(sceneA);
    expect(large.height).toBeGreaterThan(small.height);
    const largeSegment = await segmentOf(large.url);
    const largeHandle = handleOf(largeSegment);
    expect((await get(largeSegment)).status).toBe(200);

    const plansBefore = plans.length;
    // The small rung's grant, presenting the large rung's session: refused, no session reused.
    const forged = new URL(local(small.url));
    forged.searchParams.set('playSessionId', largeHandle);
    expect((await fetch(forged)).status).toBe(404);
    expect(plans.length).toBe(plansBefore);
    // And the large session's segments through the small rung's grant.
    const crossSegment = largeSegment.replace(grantOf(largeSegment), grantOf(small.url));
    expect((await get(crossSegment)).status).toBe(404);
    // The small rung still plays with its own session.
    expect((await get(await segmentOf(small.url))).status).toBe(200);
  });

  it("refuses scene B's grant with scene A's session handle", async () => {
    const [rungA] = await rungsOf(sceneA);
    const [rungB] = await rungsOf(sceneB);
    const segmentA = await segmentOf(rungA.url);
    const handleA = handleOf(segmentA);

    const crossSegment = segmentA.replace(grantOf(segmentA), grantOf(rungB.url));
    expect((await get(crossSegment)).status).toBe(404);
    const forged = new URL(local(rungB.url));
    forged.searchParams.set('playSessionId', handleA);
    expect((await fetch(forged)).status).toBe(404);
    expect((await get(segmentA)).status).toBe(200);
  });
});
