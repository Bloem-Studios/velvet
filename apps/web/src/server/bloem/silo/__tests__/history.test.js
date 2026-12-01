// @vitest-environment node
import crypto from 'node:crypto';

import { afterEach, describe, expect, it } from 'vitest';

import { toSiloHistoryEntry } from '../history.js';
import {
  ADA,
  HISTORY_FIXTURE,
  HISTORY_PATH,
  INSTANT,
  SECRET_VALUES,
  SERVICE_TOKEN,
  closeServers,
  jsonType,
  logged,
  startFacade,
} from './helpers/facade.js';

// Contracts these tests pin:
// - Silo (bloem-server internal/apiv2 admin_playback_history.go): AdminPlaybackHistoryEntry, whose
//   OpenAPI schema (contracts/api/v2/openapi.json) marks every property required; the list
//   parameters (limit, cursor, user_id, profile_id, completed=all|true|false); the capabilities
//   document; the paged envelope and 3-digit-millisecond instants (wire.go).
// - Android (bloem-admin-android origin/main activity/PlaybackHistoryEntry.kt, Json
//   { ignoreUnknownKeys = true }: no null coercion, Int? must be a JSON integer).
// - iOS (bloem-admin-apple origin/main Activity/PlaybackHistoryEntry.swift, a hand-written
//   init(from:) decoded with JSONDecoder.iso8601, which needs fractional-second instants).
// - Velvet Core (apps/server/internal/httpapi/bloem_activity_routes.go bloemHistoryEntryJSON):
//   GET /api/v1/bloem/admin/activity/history?accountDigest&completed&limit&cursor →
//   {items, nextCursor}.

afterEach(closeServers);

const BOB = HISTORY_FIXTURE.items[1].accountDigest;
const LIST = '/api/v2/admin/playback-history';

const rowsById = (res) => Object.fromEntries(res.json.items.map((row) => [row.session_id, row]));

// Every property of Silo's AdminPlaybackHistoryEntry; the OpenAPI schema requires all of them.
const SILO_REQUIRED = [
  'session_id',
  'user_id',
  'username',
  'profile_id',
  'profile_name',
  'media_item_id',
  'media_file_id',
  'media_title',
  'media_type',
  'play_method',
  'started_at',
  'ended_at',
  'end_position_seconds',
  'duration_seconds',
  'completed',
  'played_seconds',
  'series_title',
  'season_number',
  'episode_number',
  'measured',
  'start_position_seconds',
  'paused_seconds',
  'measured_since',
  'measured_until',
  'client_ip',
  'device_id',
  'device_platform',
  'client_name',
  'client_version',
  'video_decision',
  'audio_decision',
  'end_reason',
  'subtitle',
  'lifecycle_seq',
  'route_facts_recorded',
  'target_video_codec',
  'target_resolution',
  'target_audio_codec',
  'target_audio_channels',
  'output_container',
  'output_protocol',
  'target_bitrate_kbps',
  'transcode_hw_accel',
  'tone_map_mode',
  'adaptation_reasons',
  'reporting_node',
  'stream_location',
  'compat_origin',
  'is_jellyfin_client',
  'routing_execution',
  'routing_execution_node_id',
  'routing_execution_node_name',
  'routing_egress',
  'routing_egress_node_id',
  'routing_egress_node_name',
  'source_video_codec',
  'source_resolution',
  'source_audio_codec',
  'source_audio_channels',
  'source_container',
  'source_bitrate_kbps',
  'source_hdr',
  'source_video_range_type',
  'library_id',
  'library_name',
];

// Android PlaybackHistoryEntry.kt: properties without a default are required keys with that type;
// a non-null property with a default may be absent but never null (no coerceInputValues); a
// nullable one may be absent or null. Int? fields reject non-integer JSON numbers.
const ANDROID_REQUIRED = {
  session_id: 'string',
  user_id: 'string',
  username: 'string',
  media_title: 'string',
  media_type: 'string',
  completed: 'boolean',
  started_at: 'string',
};
const ANDROID_NON_NULL_STRINGS = [
  'profile_id',
  'profile_name',
  'media_item_id',
  'play_method',
  'series_title',
];
const ANDROID_NULLABLE = {
  end_position_seconds: 'number',
  duration_seconds: 'number',
  watched_seconds: 'number',
  played_seconds: 'number',
  paused_seconds: 'number',
  ended_at: 'string',
  client_ip: 'string',
  device_platform: 'string',
  client_name: 'string',
  client_version: 'string',
  video_decision: 'string',
  audio_decision: 'string',
  end_reason: 'string',
};
const ANDROID_INT_OPTIONAL = ['season_number', 'episode_number'];

function assertAndroidDecodes(row) {
  const id = row.session_id;
  for (const [key, type] of Object.entries(ANDROID_REQUIRED)) {
    expect(Object.hasOwn(row, key), `${id}: ${key} present`).toBe(true);
    expect(jsonType(row[key]), `${id}: ${key}`).toBe(type);
  }
  for (const key of ANDROID_NON_NULL_STRINGS) {
    if (!Object.hasOwn(row, key)) continue;
    expect(jsonType(row[key]), `${id}: ${key} (non-null String)`).toBe('string');
  }
  for (const [key, type] of Object.entries(ANDROID_NULLABLE)) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(jsonType(row[key]), `${id}: ${key}`).toBe(type);
  }
  for (const key of ANDROID_INT_OPTIONAL) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(Number.isInteger(row[key]), `${id}: ${key} integer`).toBe(true);
  }
}

// iOS PlaybackHistoryEntry.swift: decode() keys are required with that type; decodeIfPresent()
// keys may be absent or null but must have the type when present. Dates go through
// JSONDecoder.iso8601 (ISO 8601 with or without fractional seconds).
const IOS_REQUIRED = {
  session_id: 'string',
  username: 'string',
  media_title: 'string',
  media_type: 'string',
  completed: 'boolean',
};
const IOS_OPTIONAL = {
  user_id: 'string',
  profile_id: 'string',
  profile_name: 'string',
  play_method: 'string',
  end_position_seconds: 'number',
  watched_seconds: 'number',
  duration_seconds: 'number',
  played_seconds: 'number',
  paused_seconds: 'number',
  series_title: 'string',
  end_reason: 'string',
  client_name: 'string',
  client_version: 'string',
  device_platform: 'string',
  client_ip: 'string',
};
const IOS_INT_OPTIONAL = ['season_number', 'episode_number'];
const isIosDate = (value) =>
  typeof value === 'string' &&
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/.test(value) &&
  Number.isFinite(Date.parse(value));

function assertIosDecodes(row) {
  const id = row.session_id;
  for (const [key, type] of Object.entries(IOS_REQUIRED)) {
    expect(jsonType(row[key]), `${id}: ${key}`).toBe(type);
  }
  expect(isIosDate(row.started_at), `${id}: started_at`).toBe(true);
  if (Object.hasOwn(row, 'ended_at') && row.ended_at !== null) {
    expect(isIosDate(row.ended_at), `${id}: ended_at`).toBe(true);
  }
  for (const [key, type] of Object.entries(IOS_OPTIONAL)) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(jsonType(row[key]), `${id}: ${key}`).toBe(type);
  }
  for (const key of IOS_INT_OPTIONAL) {
    if (!Object.hasOwn(row, key) || row[key] === null) continue;
    expect(Number.isInteger(row[key]), `${id}: ${key} integer`).toBe(true);
  }
}

/** The fields Velvet does not know: null (or Silo's empty value) on every row. */
const UNKNOWN_FIELDS = {
  series_title: '',
  season_number: null,
  episode_number: null,
  start_position_seconds: null,
  device_id: null,
  client_version: null,
  subtitle: null,
  lifecycle_seq: null,
  route_facts_recorded: false,
  target_video_codec: null,
  target_resolution: null,
  target_audio_codec: null,
  target_audio_channels: null,
  output_container: null,
  output_protocol: null,
  target_bitrate_kbps: null,
  transcode_hw_accel: null,
  tone_map_mode: null,
  adaptation_reasons: [],
  compat_origin: false,
  is_jellyfin_client: false,
  routing_execution: null,
  routing_execution_node_id: null,
  routing_execution_node_name: null,
  routing_egress: null,
  routing_egress_node_id: null,
  routing_egress_node_name: null,
  source_video_codec: null,
  source_audio_codec: null,
  source_audio_channels: null,
  source_container: null,
  source_hdr: null,
  source_video_range_type: null,
};

describe('Silo façade: playback history', () => {
  it('test_history_mapping_and_android_required_fields', async () => {
    const ctx = await startFacade();
    const res = await ctx.as('GET', LIST);
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.json.items).toHaveLength(HISTORY_FIXTURE.items.length);
    const rows = rowsById(res);
    const [ended, open, remux] = HISTORY_FIXTURE.items;

    // A finished viewing with everything known.
    expect(rows['vw-ended-1']).toEqual({
      ...UNKNOWN_FIELDS,
      session_id: 'vw-ended-1',
      user_id: ADA,
      username: 'Ada Admin',
      profile_id: ADA,
      profile_name: 'Ada Admin',
      media_item_id: ended.sceneId,
      media_file_id: ended.sceneId,
      media_title: 'The Long Take',
      media_type: 'movie',
      play_method: 'transcode',
      started_at: '2026-11-30T08:00:01.987Z',
      ended_at: '2026-11-30T09:30:00.123Z',
      end_position_seconds: 5400.5,
      duration_seconds: 5423.456,
      completed: true,
      played_seconds: 5101.25,
      measured: true,
      paused_seconds: 0,
      measured_since: '2026-11-30T08:00:01.987Z',
      measured_until: '2026-11-30T09:29:58.500Z',
      client_ip: '203.0.113.7',
      device_platform: 'web',
      client_name: 'Velvet Web',
      video_decision: 'transcode',
      audio_decision: 'transcode',
      end_reason: 'stopped',
      reporting_node: 'velvet',
      stream_location: 'remote',
      source_resolution: '1080p',
      source_bitrate_kbps: 18457,
      library_id: ended.libraryId,
      library_name: 'Movies',
    });

    // Not ended (Core's endedAt null): ended_at is the last activity, end_reason unknown.
    expect(rows['vw-open-2']).toMatchObject({
      user_id: BOB,
      profile_id: BOB,
      username: 'Unknown',
      // Silo: the profile id when no profile name was recorded.
      profile_name: BOB,
      media_item_id: open.sceneId,
      media_title: '',
      play_method: 'direct',
      video_decision: 'direct',
      audio_decision: 'direct',
      started_at: '2026-11-30T07:00:00.000Z',
      ended_at: '2026-11-30T07:12:30.250Z',
      end_reason: null,
      completed: false,
      end_position_seconds: 0,
      played_seconds: 0,
      duration_seconds: null,
      client_ip: null,
      source_resolution: null,
      source_bitrate_kbps: null,
      library_id: open.libraryId,
      library_name: null,
    });

    // Remux; units: ms → fractional seconds, bits/s → whole kbps.
    expect(rows['vw-remux-3']).toMatchObject({
      username: 'ada@example.test',
      profile_name: 'ada@example.test',
      play_method: 'remux',
      video_decision: 'remux',
      audio_decision: 'remux',
      ended_at: '2026-11-29T21:00:02.000Z',
      end_reason: 'stopped',
      duration_seconds: 1.499,
      end_position_seconds: 1.501,
      played_seconds: 1.501,
      source_bitrate_kbps: 2,
      source_resolution: '720p',
      library_id: remux.libraryId,
      library_name: 'Clips',
    });

    // Nulls everywhere: still a full row; unreadable and zero times fall back to now.
    const nowText = new Date(ctx.clock.now()).toISOString();
    expect(rows['vw-nulls-4']).toMatchObject({
      ...UNKNOWN_FIELDS,
      user_id: 'unknown',
      profile_id: 'unknown',
      username: 'Unknown',
      media_item_id: '',
      media_file_id: 'unknown',
      media_title: '',
      play_method: '',
      video_decision: null,
      audio_decision: null,
      started_at: nowText,
      ended_at: nowText,
      end_reason: null,
      completed: false,
      end_position_seconds: 0,
      played_seconds: 0,
      duration_seconds: null,
      library_id: null,
      library_name: null,
    });

    for (const row of res.json.items) {
      // Silo's schema: every property present.
      expect(Object.keys(row).sort(), row.session_id).toEqual([...SILO_REQUIRED].sort());
      for (const key of ['started_at', 'ended_at', 'measured_since', 'measured_until']) {
        expect(row[key], `${row.session_id}: ${key}`).toMatch(INSTANT);
      }
      assertAndroidDecodes(row);
      assertIosDecodes(row);
    }

    // The mapping alone, for a row Core sent with nothing at all.
    const bare = toSiloHistoryEntry({}, { now: ctx.clock.now() });
    expect(Object.keys(bare).sort()).toEqual([...SILO_REQUIRED].sort());
    assertAndroidDecodes(bare);
    assertIosDecodes(bare);
  });

  it('test_history_paging_passes_cursor', async () => {
    const ctx = await startFacade();
    const first = await ctx.as('GET', `${LIST}?limit=2`);
    expect(first.status).toBe(200);
    expect(Object.keys(first.json).sort()).toEqual(['items', 'page']);
    expect(first.json.items.map((row) => row.session_id)).toEqual(['vw-ended-1', 'vw-open-2']);
    expect(first.json.page.has_more).toBe(true);
    const cursor = first.json.page.next_cursor;
    expect(typeof cursor).toBe('string');
    expect(ctx.core.state.calls.at(-1)).toMatchObject({
      method: 'GET',
      path: HISTORY_PATH,
      query: { limit: '2' },
    });
    // Core is read with the gateway's service token and Velvet's API version.
    const headers = new Headers(ctx.core.state.calls.at(-1).headers);
    expect(headers.get('authorization')).toBe(`Bearer ${SERVICE_TOKEN}`);
    expect(headers.get('velvet-api-version')).toBe('v1');

    // Core's cursor goes back to Core unchanged.
    const second = await ctx.as('GET', `${LIST}?limit=2&cursor=${encodeURIComponent(cursor)}`);
    expect(second.status).toBe(200);
    expect(ctx.core.state.calls.at(-1).query).toEqual({ limit: '2', cursor });
    expect(second.json.items.map((row) => row.session_id)).toEqual(['vw-remux-3', 'vw-nulls-4']);
    // The last page: no next_cursor at all.
    expect(second.json.page).toEqual({ has_more: false });

    // No limit: Silo's default of 50.
    await ctx.as('GET', LIST);
    expect(ctx.core.state.calls.at(-1).query).toEqual({ limit: '50' });
    await ctx.as('GET', `${LIST}?limit=200`);
    expect(ctx.core.state.calls.at(-1).query).toEqual({ limit: '200' });

    // Bad paging input is a 400 without asking Core.
    const calls = ctx.core.state.calls.length;
    const b64 = (value) => Buffer.from(value, 'utf8').toString('base64url');
    for (const query of [
      'limit=0',
      'limit=201',
      'limit=ten',
      'limit=2.5',
      'limit=-1',
      'limit=1&limit=2',
      'cursor=%%%',
      'cursor=bm9wZQ',
      `cursor=${b64('2026-11-30T09:29:58.5Z|')}`,
      `cursor=${b64('yesterday|vw-ended-1')}`,
      `cursor=${b64('2026-11-30T09:29:58.5Z|vw-ended-1')}%3D%3D`,
      `cursor=${'A'.repeat(8193)}`,
      'cursor=a&cursor=b',
    ]) {
      const bad = await ctx.as('GET', `${LIST}?${query}`);
      expect(bad.status, query).toBe(400);
      expect(bad.json, query).toEqual({ error: 'invalid_request' });
    }
    expect(ctx.core.state.calls).toHaveLength(calls);

    // A well-formed cursor Core did not issue: Core's 400 is the app's 400, not an outage.
    const foreign = await ctx.as('GET', `${LIST}?cursor=${b64('2026-01-01T00:00:00Z|nope')}`);
    expect(foreign.status).toBe(400);
    expect(foreign.json).toEqual({ error: 'invalid_request' });

    // No history: an empty page.
    const empty = await startFacade({ fake: { history: [] } });
    expect((await empty.as('GET', LIST)).json).toEqual({ items: [], page: { has_more: false } });
  });

  it('test_history_filters_map_to_core', async () => {
    const ctx = await startFacade();
    const ask = async (query) => {
      const res = await ctx.as('GET', `${LIST}?${query}`);
      return { res, core: ctx.core.state.calls.at(-1).query };
    };

    // user_id and profile_id are both Velvet's account digest.
    let { res, core } = await ask(`user_id=${ADA}`);
    expect(core).toEqual({ accountDigest: ADA, limit: '50' });
    expect(res.json.items.map((row) => row.session_id)).toEqual(['vw-ended-1', 'vw-remux-3']);
    ({ core } = await ask(`profile_id=${ADA}`));
    expect(core).toEqual({ accountDigest: ADA, limit: '50' });
    ({ core } = await ask(`user_id=${ADA}&profile_id=${ADA}`));
    expect(core).toEqual({ accountDigest: ADA, limit: '50' });
    ({ core } = await ask(`user_id=%20${ADA}%20`));
    expect(core).toEqual({ accountDigest: ADA, limit: '50' });

    // A user and a profile that are not the same account match nothing; Core is not asked.
    const calls = ctx.core.state.calls.length;
    const mismatch = await ctx.as('GET', `${LIST}?user_id=${ADA}&profile_id=${BOB}`);
    expect(mismatch.status).toBe(200);
    expect(mismatch.json).toEqual({ items: [], page: { has_more: false } });
    expect(ctx.core.state.calls).toHaveLength(calls);

    // completed: all|true|false.
    ({ res, core } = await ask('completed=true'));
    expect(core).toEqual({ completed: 'true', limit: '50' });
    expect(res.json.items.map((row) => row.session_id)).toEqual(['vw-ended-1']);
    ({ core } = await ask('completed=false&limit=10'));
    expect(core).toEqual({ completed: 'false', limit: '10' });
    ({ core } = await ask('completed=all'));
    expect(core).toEqual({ limit: '50' });
    ({ core } = await ask(`completed=false&user_id=${ADA}`));
    expect(core).toEqual({ accountDigest: ADA, completed: 'false', limit: '50' });

    // Silo's other filters are ignored, not passed on and not refused.
    ({ res, core } = await ask(
      'search=long&media_item_id=x&series_id=y&library_id=1&play_method=direct' +
        '&ended_after=2026-01-01T00:00:00Z&ended_before=bogus&stream_location=local' +
        '&subtitle_burn_in=true&device_platform=ios&client_name=x&adaptation_reason=z' +
        '&source_video_codec=h264&started_after=x&started_before=y'
    ));
    expect(res.status).toBe(200);
    expect(core).toEqual({ limit: '50' });

    // Bad filter values are a 400 without asking Core.
    const before = ctx.core.state.calls.length;
    for (const query of [
      'completed=yes',
      'completed=TRUE',
      'completed=true&completed=false',
      'user_id=a&user_id=b',
      `profile_id=${'p'.repeat(1025)}`,
    ]) {
      const bad = await ctx.as('GET', `${LIST}?${query}`);
      expect(bad.status, query).toBe(400);
      expect(bad.json, query).toEqual({ error: 'invalid_request' });
    }
    expect(ctx.core.state.calls).toHaveLength(before);
  });

  it('answers the history capabilities with only what Velvet fills', async () => {
    const ctx = await startFacade();
    const res = await ctx.as('GET', `${LIST}/capabilities`);
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.json).toEqual({
      revision: expect.stringMatching(/^[0-9a-f]{16}$/),
      state: 'available',
      allowed: true,
      available: true,
      ended_before: false,
      watch_measurement: false,
      client_ip: true,
      device_identity: false,
      client_identity: false,
      stream_decisions: true,
      end_reason: true,
      end_reason_values: ['stopped'],
      lifecycle_seq: false,
      route_facts: false,
      rich_filters: false,
      session_detail: false,
      series_filter: false,
    });
    expect(ctx.core.state.calls).toEqual([]);
    // One finalized entry by id is not served.
    const detail = await ctx.as('GET', `${LIST}/vw-ended-1`);
    expect(detail.status).toBe(404);
    expect(detail.json).toMatchObject({ error: 'not_found' });
  });

  it('answers 503 when Core fails, without leaking the token', async () => {
    const ctx = await startFacade({ coreOptions: { timeoutMs: 50 } });
    for (const failure of ['throw', 'hang', 500, 503, 401, 403, 404, 'html']) {
      ctx.core.state.failure = failure;
      const res = await ctx.as('GET', LIST);
      expect(res.status, String(failure)).toBe(503);
      expect(res.json, String(failure)).toEqual({ error: 'service_unavailable' });
      expect(res.text).not.toContain(SERVICE_TOKEN);
    }
    expect(ctx.logger.error).toHaveBeenCalled();
    for (const value of SECRET_VALUES) expect(logged(ctx.logger)).not.toContain(value);
  });

  it('requires a façade token and rate limits every history route', async () => {
    const ctx = await startFacade();
    const routes = [LIST, `${LIST}/capabilities`];
    for (const path of routes) {
      for (const headers of [
        {},
        { authorization: `Bearer ${SERVICE_TOKEN}` },
        { authorization: `Bearer ${crypto.randomBytes(32).toString('base64url')}` },
        { cookie: 'velvet.sid=s%3Aabc' },
      ]) {
        const res = await ctx.request('GET', path, { headers });
        expect(res.status, `${path} ${JSON.stringify(headers)}`).toBe(401);
        expect(res.json).toEqual({ error: 'unauthenticated' });
      }
      expect(ctx.limited).toContain(`GET ${path}`);
    }
    expect(ctx.core.state.calls).toEqual([]);
  });
});
