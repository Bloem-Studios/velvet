// @vitest-environment node
import crypto from 'node:crypto';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { CoreUnavailableError, createCoreClient } from '../core.js';
import { verifyPoster } from '../crypto.js';
import { createSiloFacadeRouter } from '../router.js';
import { toSiloSession } from '../sessions.js';
import { createSiloTokenStore } from '../tokenStore.js';
import { fakeClock, fakeStore } from './helpers/memoryStore.js';

// Contracts these tests pin:
// - Silo (bloem-server internal/apiv2): AdminPlaybackSession (admin_sessions.go), the command and
//   terminate receipts (admin_playback_commands.go, admin_playback_terminate.go), the paged
//   envelope and 3-digit-millisecond instants (wire.go).
// - Android (bloem-admin-android origin/main streams/AdminSession.kt, decoded with
//   Json { ignoreUnknownKeys = true }: no null coercion, Int? must be a JSON integer).
// - iOS (bloem-admin-apple origin/main Streams/AdminSession.swift, synthesized Decodable).
// - Neither app decodes the stop or terminate receipt (Android postOnce<Unit>, iOS EmptyResponse).

const FIXTURE = JSON.parse(readFileSync(new URL('./fixtures/velvet-live.json', import.meta.url)));
const CORE = 'http://core.test';
const SERVICE_TOKEN = `gateway-service-token-${'s'.repeat(40)}`;
const PUBLIC_URL = 'https://velvet.example.test';
const ISSUER = 'https://auth.example.test/application/o/velvet/';
const POSTER_KEY = crypto.randomBytes(32).toString('base64');
const ENV = Object.freeze({
  BLOEM_SILO_TOKEN_KEY: crypto.randomBytes(32).toString('base64'),
  BLOEM_SILO_POSTER_KEY: POSTER_KEY,
  BLOEM_SILO_SERVER_ID: '3f2a9d5e-6b1c-4c7e-9a0d-2f4b8c1e7a35',
});
const LIVE_PATH = '/api/v1/bloem/admin/activity/live';
const ADA = FIXTURE.items[0].accountDigest;
const COMMAND_ID = '3FA85F64-5717-4562-B3FC-2C963F66AFA6';
const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;

// Values the façade must never log (tokens, emails, client addresses).
const SECRET_VALUES = [SERVICE_TOKEN, 'ada@example.test', '203.0.113.7', '198.51.100.23'];

const fakeOidc = () => ({
  authority: ISSUER,
  clientId: 'velvet',
  clientSecret: 'client-secret',
  discovery: vi.fn(),
  buildAuthorizationUrl: vi.fn(),
  authorizationCodeGrant: vi.fn(),
  refreshTokenGrant: vi.fn(),
  fetchUserInfo: vi.fn(),
  randomNonce: () => 'nonce',
});

/** Core's play log routes over a fake fetch: live list and stop, with switchable failures. */
function fakeCore(items = FIXTURE.items) {
  const state = {
    live: items.map((item) => ({ ...item })),
    // 'throw' | 'hang' | a status number | 'html' | null
    failure: null,
    calls: [],
  };
  const fetchImpl = vi.fn(async (url, init = {}) => {
    const target = new URL(String(url));
    const method = init.method ?? 'GET';
    state.calls.push({
      method,
      path: target.pathname,
      search: target.search,
      headers: init.headers,
    });
    if (state.failure === 'throw') throw new TypeError('fetch failed: connect ECONNREFUSED');
    if (state.failure === 'hang') {
      return new Promise((resolve, reject) => {
        init.signal?.addEventListener('abort', () => reject(init.signal.reason));
      });
    }
    if (typeof state.failure === 'number') {
      return Response.json(
        { error: { code: 'internal_error', message: `token ${SERVICE_TOKEN}` } },
        { status: state.failure }
      );
    }
    if (state.failure === 'html') {
      return new Response('<html>bad gateway</html>', {
        status: 200,
        headers: { 'content-type': 'text/html' },
      });
    }
    if (method === 'GET' && target.pathname === LIVE_PATH) {
      return Response.json({ items: state.live });
    }
    if (method === 'DELETE' && target.pathname.startsWith(`${LIVE_PATH}/`)) {
      const id = decodeURIComponent(target.pathname.slice(LIVE_PATH.length + 1));
      const index = state.live.findIndex((item) => item.sessionId === id);
      if (index < 0) {
        return Response.json(
          { error: { code: 'playback_not_found', message: 'The playback session was not found.' } },
          { status: 404 }
        );
      }
      state.live.splice(index, 1);
      return new Response(null, { status: 204 });
    }
    return Response.json({ error: { code: 'not_found' } }, { status: 404 });
  });
  return { state, fetchImpl };
}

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

async function start({ items, coreOptions = {}, ...overrides } = {}) {
  const clock = fakeClock();
  const store = fakeStore(clock);
  const core = fakeCore(items);
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const limited = [];
  const app = express();
  app.use(
    createSiloFacadeRouter({
      env: ENV,
      store,
      oidc: fakeOidc(),
      logger,
      rateLimiter: (req, res, next) => {
        limited.push(`${req.method} ${req.path}`);
        next();
      },
      publicUrl: PUBLIC_URL,
      core: createCoreClient({
        baseUrl: `${CORE}/`,
        serviceToken: SERVICE_TOKEN,
        fetchImpl: core.fetchImpl,
        ...coreOptions,
      }),
      now: clock.now,
      ...overrides,
    })
  );
  app.use((req, res) => res.status(299).type('text/plain').send('velvet'));
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();

  const request = (method, path, { headers = {}, body } = {}) =>
    new Promise((resolve, reject) => {
      const payload =
        body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body);
      const req = http.request(
        {
          host: '127.0.0.1',
          port,
          method,
          path,
          // One connection per request: a 401 that leaves a body unread closes its socket.
          agent: false,
          headers: {
            ...(payload === undefined ? {} : { 'content-type': 'application/json' }),
            ...headers,
          },
        },
        (res) => {
          const chunks = [];
          res.on('data', (chunk) => chunks.push(chunk));
          res.on('end', () => {
            const text = Buffer.concat(chunks).toString('utf8');
            let json;
            try {
              json = JSON.parse(text);
            } catch {
              json = undefined;
            }
            resolve({ status: res.statusCode, headers: res.headers, text, json });
          });
        }
      );
      req.on('error', reject);
      if (payload !== undefined) req.write(payload);
      req.end();
    });

  const tokens = createSiloTokenStore({
    store,
    tokenKey: ENV.BLOEM_SILO_TOKEN_KEY,
    now: clock.now,
  });
  const issued = await tokens.issueTokens(
    {
      subject: 'ak-sub-1',
      issuer: ISSUER,
      accountDigest: ADA,
      displayName: 'Ada Admin',
      email: 'ada@example.test',
      username: 'ada',
    },
    'ak-refresh-1'
  );
  const auth = { authorization: `Bearer ${issued.accessToken}` };
  const as = (method, path, options = {}) =>
    request(method, path, { ...options, headers: { ...auth, ...options.headers } });
  return { request, as, auth, clock, core, logger, limited };
}

/** Everything the façade logged, as one string. */
const logged = (logger) =>
  JSON.stringify(
    Object.values(logger).flatMap((fn) =>
      typeof fn === 'function' && fn.mock ? fn.mock.calls : []
    )
  );

const rowsById = (res) => Object.fromEntries(res.json.items.map((row) => [row.session_id, row]));

// Android AdminSession.kt: the properties without a default are required keys; a nullable one
// with a default may be absent or null; a non-null one with a default may be absent but never
// null (no coerceInputValues). Int? fields reject non-integer JSON numbers.
const ANDROID_REQUIRED = {
  session_id: 'string',
  user_id: 'string',
  username: 'string',
  profile_id: 'string',
  media_title: 'string',
  media_type: 'string',
  play_method: 'string',
  position_seconds: 'number',
  file_duration: 'number?',
  is_paused: 'boolean',
};
const ANDROID_INT_OPTIONAL = [
  'stream_bitrate_kbps',
  'source_bitrate_kbps',
  'target_bitrate_kbps',
  'source_audio_channels',
  'source_video_height',
  'target_audio_channels',
  'season_number',
  'episode_number',
];
const ANDROID_STRING_OPTIONAL = [
  'profile_name',
  'device_platform',
  'client_name',
  'video_decision',
  'audio_decision',
  'effective_play_method',
  'transcode_hw_accel',
  'source_video_resolution',
  'source_video_codec',
  'target_resolution',
  'target_video_codec',
  'source_audio_codec',
  'target_audio_codec',
  'series_title',
  'series_name',
  'episode_name',
  'stream_location',
  'client_label',
  'client_label_full',
  'client_version',
  'client_ip',
  'started_at',
  'updated_at',
  'reporting_node',
  'node_display_name',
  'source_container',
  'source_audio_language',
  'source_audio_title',
  'tone_map_mode',
  'output_container',
  'output_protocol',
  'routing_workload',
  'routing_execution',
  'routing_execution_node_name',
  'routing_execution_node_id',
  'routing_egress',
  'routing_egress_node_name',
  'routing_egress_node_id',
  'poster_url',
  'media_item_id',
  'client_user_agent',
  'routing_network_provider',
];

const jsonType = (value) =>
  value === null ? 'null' : Array.isArray(value) ? 'array' : typeof value;

function assertAndroidDecodes(row) {
  for (const [key, type] of Object.entries(ANDROID_REQUIRED)) {
    expect(Object.hasOwn(row, key), `${row.session_id}: ${key} present`).toBe(true);
    const actual = jsonType(row[key]);
    if (type === 'number?') {
      expect(['number', 'null'], `${row.session_id}: ${key}`).toContain(actual);
    } else {
      expect(actual, `${row.session_id}: ${key}`).toBe(type);
    }
  }
  expect(Number.isFinite(row.position_seconds)).toBe(true);
  // Boolean = false: absent is fine, null is a decode error.
  expect(jsonType(row.transcode_audio), `${row.session_id}: transcode_audio`).toBe('boolean');
  for (const key of ANDROID_INT_OPTIONAL) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(Number.isInteger(row[key]), `${row.session_id}: ${key} integer`).toBe(true);
  }
  for (const key of ANDROID_STRING_OPTIONAL) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(jsonType(row[key]), `${row.session_id}: ${key}`).toBe('string');
  }
  if (Object.hasOwn(row, 'adaptation_reasons') && row.adaptation_reasons !== null) {
    expect(row.adaptation_reasons.every((value) => typeof value === 'string')).toBe(true);
  }
}

// iOS AdminSession.swift: non-optional properties are required with that type; optional ones
// (decodeIfPresent) may be absent or null but must have the right type when present.
const IOS_REQUIRED = {
  session_id: 'string',
  username: 'string',
  media_title: 'string',
  media_type: 'string',
  play_method: 'string',
  position_seconds: 'number',
  is_paused: 'boolean',
};
const IOS_INT_OPTIONAL = ANDROID_INT_OPTIONAL;
const IOS_DOUBLE_OPTIONAL = ['file_duration'];
const IOS_BOOL_OPTIONAL = ['transcode_audio'];
const IOS_STRING_OPTIONAL = ANDROID_STRING_OPTIONAL.filter(
  (key) => !['routing_execution_node_id', 'routing_egress_node_id'].includes(key)
);

function assertIosDecodes(row) {
  for (const [key, type] of Object.entries(IOS_REQUIRED)) {
    expect(jsonType(row[key]), `${row.session_id}: ${key}`).toBe(type);
  }
  // FlexibleIdentifier: a string or an Int64.
  if (Object.hasOwn(row, 'user_id') && row.user_id !== null) {
    expect(typeof row.user_id === 'string' || Number.isInteger(row.user_id)).toBe(true);
  }
  const optional = [
    [IOS_INT_OPTIONAL, (value) => Number.isInteger(value)],
    [IOS_DOUBLE_OPTIONAL, (value) => typeof value === 'number'],
    [IOS_BOOL_OPTIONAL, (value) => typeof value === 'boolean'],
    [IOS_STRING_OPTIONAL, (value) => typeof value === 'string'],
  ];
  for (const [keys, ok] of optional) {
    for (const key of keys) {
      if (!Object.hasOwn(row, key) || row[key] === null) continue;
      expect(ok(row[key]), `${row.session_id}: ${key}`).toBe(true);
    }
  }
}

const posterToken = (url) => url.slice('/api/bloem/silo/poster/'.length);
const posterExp = (url) =>
  Number(Buffer.from(posterToken(url).split('.')[0], 'base64url').toString('utf8').split('|')[2]);

describe('Silo façade: admin sessions', () => {
  it('test_session_mapping_fields_units_and_time_format', async () => {
    const ctx = await start();
    const res = await ctx.as('GET', '/api/v2/admin/sessions');
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    const rows = rowsById(res);
    const nowSeconds = Math.floor(ctx.clock.now() / 1000);

    const transcode = rows['ps-transcode-1'];
    const source = FIXTURE.items[0];
    expect(transcode).toEqual({
      session_id: 'ps-transcode-1',
      user_id: ADA,
      profile_id: ADA,
      username: 'Ada Admin',
      media_file_id: source.sceneId,
      requested_media_file_id: source.sceneId,
      media_item_id: source.sceneId,
      media_title: 'The Long Take',
      media_type: 'movie',
      library_id: source.libraryId,
      library_name: 'Movies',
      poster_url: expect.stringMatching(/^\/api\/bloem\/silo\/poster\/[\w-]+\.[\w-]+$/),
      play_method: 'transcode',
      effective_play_method: 'transcode',
      video_decision: 'transcode',
      audio_decision: 'transcode',
      transcode_audio: true,
      reporting_node: 'velvet',
      file_duration: 5423,
      position_seconds: 754.321,
      is_paused: false,
      has_playback_control: false,
      started_at: '2026-11-30T09:15:02.123Z',
      updated_at: '2026-11-30T09:27:44.000Z',
      client_ip: '203.0.113.7',
      client_label: 'Firefox on Linux',
      client_name: 'Velvet Web',
      device_platform: 'web',
      stream_location: 'remote',
      audio_track_index: 0,
      // Velvet's bitrate is the source rendition's, in bits per second.
      source_bitrate_kbps: 18457,
      stream_bitrate_kbps: null,
      target_bitrate_kbps: null,
      source_audio_channels: null,
      source_video_height: 1600,
      source_video_resolution: '1080p',
      subtitle: null,
    });
    // The poster link is the signed façade path for this scene, good for at least an hour.
    expect(verifyPoster(posterToken(transcode.poster_url), POSTER_KEY, nowSeconds)).toEqual({
      sceneId: source.sceneId,
      libraryId: source.libraryId,
    });
    expect(posterExp(transcode.poster_url) - nowSeconds).toBeGreaterThanOrEqual(3600);
    expect(posterExp(transcode.poster_url) - nowSeconds).toBeLessThanOrEqual(3600 + 600);
    expect(verifyPoster(posterToken(transcode.poster_url), POSTER_KEY, nowSeconds + 3599)).toEqual(
      expect.objectContaining({ sceneId: source.sceneId })
    );

    // Remux: the stream is the source; seconds and kbps round, position stays fractional.
    const remux = rows['ps-remux-3'];
    expect(remux).toMatchObject({
      username: 'ada@example.test',
      play_method: 'remux',
      effective_play_method: 'remux',
      video_decision: 'remux',
      audio_decision: 'remux',
      transcode_audio: false,
      file_duration: 1,
      position_seconds: 1.501,
      source_bitrate_kbps: 2,
      stream_bitrate_kbps: 2,
      source_video_height: 720,
      source_video_resolution: '720p',
      started_at: '2026-11-30T09:31:10.900Z',
      updated_at: '2026-11-30T09:31:40.004Z',
    });

    // Direct, with nothing known: no name, no duration, no device, no bitrate.
    const direct = rows['ps-direct-2'];
    expect(direct).toMatchObject({
      username: 'Unknown',
      media_title: '',
      media_type: 'movie',
      play_method: 'direct',
      video_decision: 'direct',
      audio_decision: 'direct',
      transcode_audio: false,
      file_duration: null,
      position_seconds: 0,
      source_bitrate_kbps: null,
      stream_bitrate_kbps: null,
      started_at: '2026-11-30T09:30:00.000Z',
      updated_at: '2026-11-30T09:30:00.500Z',
    });
    for (const key of [
      'client_ip',
      'client_label',
      'library_name',
      'source_video_height',
      'source_video_resolution',
    ]) {
      expect(Object.hasOwn(direct, key), key).toBe(false);
    }

    // Nulls everywhere: still a full row; unreadable times fall back (started: now; updated:
    // started) rather than a zero instant.
    const nulls = rows['ps-nulls-4'];
    expect(nulls).toMatchObject({
      username: 'Unknown',
      media_title: '',
      play_method: '',
      transcode_audio: false,
      file_duration: null,
      position_seconds: 0,
      started_at: new Date(ctx.clock.now()).toISOString(),
      updated_at: new Date(ctx.clock.now()).toISOString(),
    });
    for (const key of ['effective_play_method', 'video_decision', 'audio_decision', 'client_ip']) {
      expect(Object.hasOwn(nulls, key), key).toBe(false);
    }

    for (const row of res.json.items) {
      expect(row.started_at).toMatch(INSTANT);
      expect(row.updated_at).toMatch(INSTANT);
    }
  });

  it('maps a row without a poster when the signer gives none or fails', () => {
    const now = Date.UTC(2026, 10, 30, 10, 0, 0);
    const none = toSiloSession(FIXTURE.items[0], { posterUrl: () => undefined, now });
    expect(Object.hasOwn(none, 'poster_url')).toBe(false);
    const failing = toSiloSession(FIXTURE.items[0], {
      posterUrl: () => {
        throw new TypeError('bad id');
      },
      now,
    });
    expect(Object.hasOwn(failing, 'poster_url')).toBe(false);
    expect(failing.session_id).toBe('ps-transcode-1');
  });

  it('test_session_rows_satisfy_android_required_fields', async () => {
    const ctx = await start();
    const res = await ctx.as('GET', '/api/v2/admin/sessions');
    expect(res.status).toBe(200);
    expect(res.json.items).toHaveLength(FIXTURE.items.length);
    for (const row of res.json.items) assertAndroidDecodes(row);
  });

  it('test_session_rows_satisfy_ios_required_fields', async () => {
    const ctx = await start();
    const res = await ctx.as('GET', '/api/v2/admin/sessions');
    expect(res.status).toBe(200);
    expect(res.json.items).toHaveLength(FIXTURE.items.length);
    for (const row of res.json.items) assertIosDecodes(row);
  });

  it('test_sessions_envelope_and_user_filter', async () => {
    const ctx = await start();
    const ids = FIXTURE.items.map((item) => item.sessionId).sort();

    const all = await ctx.as('GET', '/api/v2/admin/sessions?limit=200');
    expect(Object.keys(all.json).sort()).toEqual(['items', 'page']);
    expect(all.json.page).toEqual({ has_more: false });
    expect(all.json.items.map((row) => row.session_id)).toEqual(ids);

    // Paged in session_id order; next_cursor only while there is more.
    const first = await ctx.as('GET', '/api/v2/admin/sessions?limit=3');
    expect(first.json.items.map((row) => row.session_id)).toEqual(ids.slice(0, 3));
    expect(first.json.page.has_more).toBe(true);
    expect(typeof first.json.page.next_cursor).toBe('string');
    const second = await ctx.as(
      'GET',
      `/api/v2/admin/sessions?limit=3&cursor=${encodeURIComponent(first.json.page.next_cursor)}`
    );
    expect(second.json.items.map((row) => row.session_id)).toEqual(ids.slice(3));
    expect(second.json.page).toEqual({ has_more: false });

    // user_id keeps that account's rows only.
    const ada = await ctx.as('GET', `/api/v2/admin/sessions?user_id=${ADA}`);
    expect(ada.json.items.map((row) => row.session_id)).toEqual(['ps-remux-3', 'ps-transcode-1']);
    expect(ada.json.items.every((row) => row.user_id === ADA)).toBe(true);
    const nobody = await ctx.as('GET', '/api/v2/admin/sessions?user_id=someone-else');
    expect(nobody.json).toEqual({ items: [], page: { has_more: false } });

    // Bad paging input is a 400, as Silo refuses it.
    for (const query of [
      'limit=0',
      'limit=201',
      'limit=ten',
      'limit=2.5',
      'cursor=%%%',
      'cursor=bm9wZQ',
    ]) {
      const bad = await ctx.as('GET', `/api/v2/admin/sessions?${query}`);
      expect(bad.status, query).toBe(400);
      expect(bad.json, query).toEqual({ error: 'invalid_request' });
    }

    // No live sessions: an empty page.
    const empty = await start({ items: [] });
    const none = await empty.as('GET', '/api/v2/admin/sessions');
    expect(none.json).toEqual({ items: [], page: { has_more: false } });

    // Core is read with the gateway's service token and Velvet's API version.
    const call = ctx.core.state.calls[0];
    expect(call).toMatchObject({ method: 'GET', path: LIVE_PATH });
    const headers = new Headers(call.headers);
    expect(headers.get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);
    expect(headers.get('velvet-api-version')).toBe('v1');
  });

  it('test_session_capabilities_list_only_what_velvet_fills', async () => {
    const ctx = await start();
    const res = await ctx.as('GET', '/api/v2/admin/sessions/capabilities');
    expect(res.status).toBe(200);
    expect(res.json).toEqual({
      revision: expect.any(String),
      state: 'available',
      allowed: true,
      available: true,
      user_filter: true,
      summary: false,
      node_observations: false,
      effective_play_method: true,
      effective_play_method_values: ['direct', 'remux', 'transcode'],
      is_jellyfin_client: false,
      transcode_hw_accel: false,
      tone_map_mode: false,
      tone_map_mode_values: [],
      client_build: false,
      client_channel: false,
      target_audio_channels: false,
      network_access_route: false,
      stream_location: true,
      node_routing: false,
      output_format: false,
      source_video_height: true,
      device_identity: true,
      lifecycle_events: false,
      adaptation_reasons: false,
      subtitle: false,
      egress: false,
      adaptation_reason_values: [],
    });
    // A static document: Core is not asked.
    expect(ctx.core.state.calls).toEqual([]);
  });

  it('test_stop_and_terminate_receipts', async () => {
    const ctx = await start();

    const stop = await ctx.as('POST', '/api/v2/admin/sessions/ps-transcode-1/stop', {
      body: { command_id: COMMAND_ID, sequence: 7 },
    });
    expect(stop.status).toBe(202);
    expect(stop.json).toEqual({
      command_id: COMMAND_ID,
      sequence: 7,
      outcome: 'applied',
      delivery: 'server',
    });
    const deleted = ctx.core.state.calls.at(-1);
    expect(deleted).toMatchObject({ method: 'DELETE', path: `${LIVE_PATH}/ps-transcode-1` });
    expect(new Headers(deleted.headers).get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);

    // Core no longer has it: the stop is a 404 the apps already handle.
    const again = await ctx.as('POST', '/api/v2/admin/sessions/ps-transcode-1/stop', {
      body: { command_id: crypto.randomUUID(), sequence: 8 },
    });
    expect(again.status).toBe(404);
    expect(again.json).toEqual({ error: 'session_not_found' });

    // Terminate: Core's stop, reported as Silo's terminate receipt; a body is optional.
    const terminate = await ctx.as('POST', '/api/v2/admin/sessions/ps-remux-3/terminate', {
      body: { reason: 'Maintenance' },
    });
    expect(terminate.status).toBe(200);
    expect(terminate.json).toEqual({
      session_id: 'ps-remux-3',
      authority_revoked: true,
      already_revoked: false,
      durable_state: 'stopped',
      client_notified: false,
      delivery: 'server',
    });
    // Already gone: still 200, already_revoked.
    for (const options of [{ body: {} }, {}]) {
      const repeat = await ctx.as('POST', '/api/v2/admin/sessions/ps-remux-3/terminate', options);
      expect(repeat.status).toBe(200);
      expect(repeat.json).toEqual({
        session_id: 'ps-remux-3',
        authority_revoked: true,
        already_revoked: true,
        durable_state: 'stopped',
        client_notified: false,
        delivery: 'server',
      });
    }

    // The session id reaches Core as one path segment.
    await ctx.as('POST', `/api/v2/admin/sessions/${encodeURIComponent('a/b c')}/terminate`, {
      body: {},
    });
    expect(ctx.core.state.calls.at(-1).path).toBe(`${LIVE_PATH}/a%2Fb%20c`);

    // A stop needs Silo's command identity; Core is not asked without one.
    const calls = ctx.core.state.calls.length;
    for (const body of [
      undefined,
      {},
      { command_id: COMMAND_ID },
      { command_id: 'not-a-uuid', sequence: 1 },
      { command_id: COMMAND_ID, sequence: 0 },
      { command_id: COMMAND_ID, sequence: 1.5 },
      { command_id: COMMAND_ID, sequence: '3' },
      { command_id: COMMAND_ID, sequence: 2 ** 53 },
    ]) {
      const bad = await ctx.as('POST', '/api/v2/admin/sessions/ps-direct-2/stop', { body });
      expect(bad.status, JSON.stringify(body)).toBe(400);
      expect(bad.json).toEqual({ error: 'invalid_request' });
    }
    const tooLong = await ctx.as('POST', `/api/v2/admin/sessions/${'x'.repeat(129)}/terminate`, {
      body: {},
    });
    expect(tooLong.status).toBe(400);
    expect(ctx.core.state.calls).toHaveLength(calls);
  });

  it('test_unsupported_commands_501_and_ws_ticket_501', async () => {
    const ctx = await start();
    for (const action of ['pause', 'resume', 'message']) {
      const res = await ctx.as('POST', `/api/v2/admin/sessions/ps-transcode-1/${action}`, {
        body: { command_id: COMMAND_ID, sequence: 1, message: 'hi' },
      });
      expect(res.status, action).toBe(501);
      expect(res.json, action).toEqual({ error: 'not_supported' });
    }
    const ticket = await ctx.as('POST', '/api/v2/events/ws-ticket');
    expect(ticket.status).toBe(501);
    expect(ticket.json).toEqual({ error: 'not_supported' });
    expect(ctx.core.state.calls).toEqual([]);
  });

  it('test_unknown_v2_route_404_json', async () => {
    const ctx = await start();
    for (const [method, path] of [
      ['GET', '/api/v2/admin/sessions/summary'],
      ['GET', '/api/v2/admin/sessions/command-capabilities'],
      ['GET', '/api/v2/admin/sessions/ps-transcode-1/stop'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/rewind'],
      ['POST', '/api/v2/admin/sessions'],
      ['GET', '/api/v2/events/ws-ticket'],
      ['GET', '/api/v2/admin/nope'],
    ]) {
      const res = await ctx.as(method, path);
      expect(res.status, `${method} ${path}`).toBe(404);
      expect(res.json, `${method} ${path}`).toEqual({ error: 'not_found' });
    }
    expect(ctx.core.state.calls).toEqual([]);
  });

  it('test_core_failure_maps_to_503', async () => {
    const ctx = await start({ coreOptions: { timeoutMs: 50 } });
    const attempts = [
      ['GET', '/api/v2/admin/sessions', undefined],
      [
        'POST',
        '/api/v2/admin/sessions/ps-transcode-1/stop',
        { command_id: COMMAND_ID, sequence: 1 },
      ],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/terminate', {}],
    ];
    for (const failure of ['throw', 'hang', 500, 503, 401, 403, 400, 'html']) {
      ctx.core.state.failure = failure;
      for (const [method, path, body] of attempts) {
        if (failure === 'html' && method !== 'GET') continue;
        const res = await ctx.as(method, path, { body });
        expect(res.status, `${failure} ${method} ${path}`).toBe(503);
        expect(res.json, `${failure} ${method} ${path}`).toEqual({ error: 'service_unavailable' });
        expect(res.text).not.toContain(SERVICE_TOKEN);
      }
    }
    // A 404 that is not Core's playback_not_found (an older Core without the play log routes)
    // is an outage, not "already stopped".
    ctx.core.state.failure = null;
    const missingRoute = await start({ coreOptions: { baseUrl: `${CORE}/elsewhere` } });
    const terminate = await missingRoute.as(
      'POST',
      '/api/v2/admin/sessions/ps-transcode-1/terminate',
      { body: {} }
    );
    expect(terminate.status).toBe(503);
    expect(terminate.json).toEqual({ error: 'service_unavailable' });

    // Failures are logged without the token, emails or addresses.
    expect(ctx.logger.warn).toHaveBeenCalled();
    for (const value of SECRET_VALUES) expect(logged(ctx.logger)).not.toContain(value);

    // Without Core settings every Core-backed route is 503 too.
    const unconfigured = await start({ core: createCoreClient({ baseUrl: '', serviceToken: '' }) });
    expect((await unconfigured.as('GET', '/api/v2/admin/sessions')).status).toBe(503);
    const noCore = await start({ core: undefined });
    expect((await noCore.as('GET', '/api/v2/admin/sessions')).status).toBe(503);
  });

  it('test_all_admin_routes_require_facade_token', async () => {
    const ctx = await start();
    const routes = [
      ['GET', '/api/v2/admin/sessions'],
      ['GET', '/api/v2/admin/sessions/capabilities'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/stop'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/terminate'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/pause'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/resume'],
      ['POST', '/api/v2/admin/sessions/ps-transcode-1/message'],
      ['POST', '/api/v2/events/ws-ticket'],
    ];
    const refused = [
      {},
      { authorization: `Bearer ${SERVICE_TOKEN}` },
      { authorization: `Bearer ${crypto.randomBytes(32).toString('base64url')}` },
      { authorization: 'Basic YWRhOnB3' },
      { cookie: 'velvet.sid=s%3Aabc' },
    ];
    for (const [method, path] of routes) {
      for (const headers of refused) {
        const res = await ctx.request(method, path, {
          headers,
          body: method === 'POST' ? { command_id: COMMAND_ID, sequence: 1 } : undefined,
        });
        expect(res.status, `${method} ${path} ${JSON.stringify(headers)}`).toBe(401);
        expect(res.json).toEqual({ error: 'unauthenticated' });
      }
    }
    expect(ctx.core.state.calls).toEqual([]);
    // Every route is rate limited.
    for (const [method, path] of routes) {
      expect(ctx.limited).toContain(`${method} ${path}`);
    }
  });
});

describe('Silo façade: Core client', () => {
  it('reads the play log with the service token, Velvet-API-Version and a 10 s timeout', async () => {
    const { fetchImpl } = fakeCore();
    const core = createCoreClient({ baseUrl: `${CORE}//`, serviceToken: SERVICE_TOKEN, fetchImpl });
    const items = await core.listLive();
    expect(items).toHaveLength(FIXTURE.items.length);
    const [url, init] = fetchImpl.mock.calls[0];
    expect(String(url)).toBe(`${CORE}${LIVE_PATH}`);
    expect(new Headers(init.headers).get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);
    expect(new Headers(init.headers).get('velvet-api-version')).toBe('v1');
    expect(init.signal).toBeInstanceOf(AbortSignal);
  });

  it('pages history with Core parameters and passes the cursor through', async () => {
    const fetchImpl = vi.fn(async () =>
      Response.json({ items: [{ id: 'v1' }], nextCursor: 'next-1' })
    );
    const core = createCoreClient({ baseUrl: CORE, serviceToken: SERVICE_TOKEN, fetchImpl });
    const page = await core.listHistory({
      accountDigest: ADA,
      completed: true,
      limit: 25,
      cursor: 'abc',
    });
    expect(page).toEqual({ items: [{ id: 'v1' }], nextCursor: 'next-1' });
    const url = new URL(String(fetchImpl.mock.calls[0][0]));
    expect(url.pathname).toBe('/api/v1/bloem/admin/activity/history');
    expect(Object.fromEntries(url.searchParams)).toEqual({
      accountDigest: ADA,
      completed: 'true',
      limit: '25',
      cursor: 'abc',
    });
    fetchImpl.mockResolvedValueOnce(Response.json({ items: [], nextCursor: null }));
    expect(await core.listHistory({})).toEqual({ items: [], nextCursor: null });
  });

  it('keeps the service token out of its errors', async () => {
    const fetchImpl = vi.fn(async () => new Response('no', { status: 403 }));
    const core = createCoreClient({ baseUrl: CORE, serviceToken: SERVICE_TOKEN, fetchImpl });
    const error = await core.listLive().catch((caught) => caught);
    expect(error).toBeInstanceOf(CoreUnavailableError);
    expect(error.status).toBe(403);
    expect(JSON.stringify({ ...error, message: error.message, stack: error.stack })).not.toContain(
      SERVICE_TOKEN
    );
  });
});
