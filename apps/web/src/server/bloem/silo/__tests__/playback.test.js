// @vitest-environment node
import crypto from 'node:crypto';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { createFileIndex } from '../fileIndex.js';
import { createIdMap } from '../ids.js';
import { closeServers as closeFacades, startFacade } from './helpers/facade.js';
import {
  CORE_SESSION,
  DURATION_MS,
  HLS_SESSIONS,
  SEGMENT,
  ETAG,
  LIBRARY,
  MEDIA,
  RENDITION,
  SCENE,
  SECRET_VALUES,
  SERVER_ID,
  closeServers,
  logged,
  sceneDocument,
  startPlayback,
} from './helpers/playbackHarness.js';

afterEach(closeServers);

const SESSION_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const type = (value) => (value === null ? 'null' : Array.isArray(value) ? 'array' : typeof value);

const expectProblem = (answer, status, code) => {
  expect(answer.status).toBe(status);
  expect(answer.headers['content-type']).toMatch(/^application\/problem\+json/);
  expect(answer.json).toMatchObject({
    type: expect.stringMatching(new RegExp(`/${code}$`)),
    status,
  });
  expect(type(answer.json.title)).toBe('string');
  expect(type(answer.json.detail)).toBe('string');
};

async function started(harness, overrides) {
  const answer = await harness.request('POST', '/api/v2/playback/start', {
    body: harness.startBody(overrides),
  });
  expect(answer.status).toBe(201);
  return answer.json;
}

const progress = (harness, sid, sample, options = {}) =>
  harness.request('POST', `/api/v2/playback/${sid}/progress`, {
    body: { installation_id: SERVER_ID, is_paused: false, ...sample },
    ...options,
  });

const stop = (harness, sid, body = {}, options = {}) =>
  harness.request('DELETE', `/api/v2/playback/${sid}`, {
    body: { installation_id: SERVER_ID, stop_id: crypto.randomUUID(), ...body },
    ...options,
  });

describe('Silo playback capabilities', () => {
  it('advertises protocol 3 with the features every app requires', async () => {
    const harness = await startPlayback();
    const answer = await harness.request('GET', '/api/v2/playback/capabilities');
    expect(answer.status).toBe(200);
    expect(answer.json).toMatchObject({
      installation_id: SERVER_ID,
      state: 'available',
      allowed: true,
      protocol_versions: [3],
      deliveries: ['original_http', 'server_remux_hls', 'server_transcode_hls'],
    });
    expect(answer.json.features).toEqual(
      expect.arrayContaining([
        'playback_plan_v3',
        'neutral_playback_v3_contract_v1',
        'header_authenticated_media_v1',
        'sequenced_progress_v1',
      ])
    );
    expect(type(answer.json.revision)).toBe('string');
    expect(answer.headers.etag).toBe(`"${answer.json.revision}"`);
    const again = await harness.request('GET', '/api/v2/playback/capabilities', {
      headers: { 'if-none-match': answer.headers.etag },
    });
    expect(again.status).toBe(304);
    expectProblem(
      await harness.request('GET', '/api/v2/playback/capabilities', { user: null }),
      401,
      'authentication_required'
    );
  });

  it('says the remote-control socket is not configured', async () => {
    const harness = await startPlayback();
    const answer = await harness.request('GET', '/api/v2/playback/sessions/control/capabilities');
    expect(answer.status).toBe(200);
    expect(answer.json).toEqual({
      available: false,
      protocol: '',
      revision: expect.any(String),
      state: 'not_configured',
      allowed: false,
    });
  });
});

describe('Silo playback start', () => {
  it('answers 201 with an original_http plan carrying every field Apple decodes', async () => {
    const harness = await startPlayback();
    const decision = await started(harness);
    expect(decision).toMatchObject({ protocol_version: 3, outcome: 'playable' });
    expect(decision.server_features).toEqual(
      expect.arrayContaining(['playback_plan_v3', 'neutral_playback_v3_contract_v1'])
    );
    expect(decision.session_id).toMatch(SESSION_ID);
    const plan = decision.playback_plan;
    const required = {
      protocol_version: 'number',
      plan_id: 'string',
      plan_attempt_key: 'string',
      delivery: 'string',
      decision_reason: 'string',
      subtitle_fidelity_policy: 'string',
      requested_media_file_id: 'string',
      effective_media_file_id: 'string',
      stream: 'object',
      timeline: 'object',
      selected_tracks: 'object',
      effective_recipe: 'object',
      claims: 'object',
      subtitle: 'object',
      transformations: 'array',
      applied_quirks: 'array',
      runtime_corrections: 'array',
      degradation_warnings: 'array',
      available_qualities: 'array',
      source: 'object',
    };
    for (const [name, kind] of Object.entries(required))
      expect([name, type(plan[name])]).toEqual([name, kind]);
    expect(plan.plan_attempt_key.trim()).not.toBe('');
    expect(plan.runtime_corrections).toEqual([]);
    expect(plan.delivery).toBe('original_http');
    expect(plan.session_id).toBe(decision.session_id);
    expect(plan.requested_media_file_id).toBe(harness.fileId);
    expect(plan.effective_media_file_id).toBe(harness.fileId);
    expect(plan.stream).toEqual({
      url: `/api/v2/stream/${decision.session_id}`,
      protocol: 'http_progressive',
      container: 'mp4',
      mime_type: 'video/mp4',
      headers: {},
      header_refresh: 'none',
    });
    expect(plan.timeline).toEqual({
      source_start_seconds: 0,
      stream_origin_seconds: 0,
      player_start_seconds: 120,
      timeline_offset_seconds: 0,
      can_seek_anywhere: true,
      seek_restoration: 'player_position',
    });
    for (const value of Object.values(plan.claims.video)) expect(type(value)).toBe('boolean');
    for (const value of Object.values(plan.claims.audio)) expect(type(value)).toBe('boolean');
    for (const value of Object.values(plan.claims.subtitles)) expect(type(value)).toBe('boolean');
    expect(Object.keys(plan.claims.video).sort()).toEqual([
      'dolby_vision',
      'hdr10',
      'hdr10_plus',
      'hlg',
    ]);
    expect(plan.subtitle).toEqual({ mode: 'off', inventory: [] });
    expect(plan.source).toMatchObject({
      media_file_id: harness.fileId,
      hdr10_plus: false,
      dv_enhancement_layer: '',
      duration_seconds: 600,
      container: 'mp4',
      video_codec: 'h264',
      audio_codec: 'aac',
      width: 1920,
      height: 1080,
    });
  });

  it('asks Core as the user: scene, media policy, plan (Now Playing), resume, history', async () => {
    const harness = await startPlayback();
    await started(harness);
    const { state } = harness.core;
    const { calls } = state;
    const paths = calls.map((call) => `${call.method} ${call.path}`);
    expect(paths).toEqual(
      expect.arrayContaining([
        `GET /api/v1/scenes/${SCENE}`,
        `HEAD /api/v1/scenes/${SCENE}/renditions/${RENDITION}/media`,
        `POST /api/v1/scenes/${SCENE}/playback-plans`,
        `GET /api/v1/libraries/${LIBRARY}/scenes/${SCENE}/resume`,
      ])
    );
    for (const call of calls) {
      expect(call.headers['Velvet-Device-Credential']).toBe(
        Buffer.from('ada:ADA-CODE-1234').toString('base64')
      );
    }
    const plan = calls.find((call) => call.path.endsWith('/playback-plans'));
    expect(plan.body).toMatchObject({ renditionId: RENDITION, startPositionMs: 120_000 });
    expect(plan.body.capabilities).toMatchObject({ allowTranscode: false, allowRemux: false });
    expect(state.activity).toEqual([
      expect.objectContaining({
        sequence: 1,
        kind: 'started',
        positionMs: 120_000,
        durationMs: DURATION_MS,
      }),
    ]);
    expect(state.history).toEqual([expect.objectContaining({ plays: 1, title: 'A Scene' })]);
  });

  it('starts where the app asks when it sends start_position', async () => {
    const harness = await startPlayback();
    const decision = await started(harness, { start_position: 0 });
    expect(decision.playback_plan.timeline.player_start_seconds).toBe(0);
    expect(
      harness.core.state.calls.some(
        (call) => call.path.endsWith('/resume') && call.method === 'GET'
      )
    ).toBe(false);
  });

  it('signs the stream URL for apps without header-authenticated media', async () => {
    const harness = await startPlayback();
    const decision = await started(harness, { client_features: [] });
    const url = decision.playback_plan.stream.url;
    expect(url).toMatch(
      new RegExp(`^/api/v2/stream/${decision.session_id}\\?st=[A-Za-z0-9_.%-]+$`)
    );
  });

  it('maps Roku-only containers: matroska is mkv', async () => {
    const harness = await startPlayback();
    harness.core.state.scene = sceneDocument('matroska,webm');
    const decision = await started(harness);
    expect(decision.playback_plan.stream).toMatchObject({
      container: 'mkv',
      mime_type: 'video/x-matroska',
    });
  });

  it('is idempotent on playback_attempt_id', async () => {
    const harness = await startPlayback();
    const body = harness.startBody();
    const first = await harness.request('POST', '/api/v2/playback/start', { body });
    const second = await harness.request('POST', '/api/v2/playback/start', { body });
    expect(second.status).toBe(201);
    expect(second.json.session_id).toBe(first.json.session_id);
    expect(second.json.playback_plan.stream.url).toBe(first.json.playback_plan.stream.url);
    expect(
      harness.core.state.calls.filter((call) => call.path.endsWith('/playback-plans'))
    ).toHaveLength(1);
    const changed = await harness.request('POST', '/api/v2/playback/start', {
      body: { ...body, start_position: 5 },
    });
    expectProblem(changed, 409, 'idempotency_conflict');
  });

  it('reports an ended attempt on a replayed start', async () => {
    const harness = await startPlayback();
    const body = harness.startBody();
    const first = await harness.request('POST', '/api/v2/playback/start', { body });
    await stop(harness, first.json.session_id);
    const replay = await harness.request('POST', '/api/v2/playback/start', { body });
    expect(replay.status).toBe(201);
    expect(replay.json).toMatchObject({
      outcome: 'adaptation_unavailable',
      terminal: { reason: 'session_expired', retryable: true },
    });
    expect(replay.json.playback_plan).toBeUndefined();
  });

  it('answers problems: unknown file, file without scene, policy, installation, body', async () => {
    const harness = await startPlayback();
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', {
        body: harness.startBody({ file_id: '999' }),
      }),
      404,
      'not_found'
    );
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', {
        body: harness.startBody({ file_id: harness.orphanFileId }),
      }),
      404,
      'not_found'
    );
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', {
        body: harness.startBody({ installation_id: 'other' }),
      }),
      409,
      'installation_changed'
    );
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', {
        body: harness.startBody({ file_id: 'abc' }),
      }),
      422,
      'validation_failed'
    );
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', { body: '{nope' }),
      400,
      'malformed_request'
    );

    harness.core.state.media = 'deny';
    const body = harness.startBody();
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', { body }),
      403,
      'permission_denied'
    );
    // The refused attempt is released: the same attempt plays once policy allows it.
    harness.core.state.media = 'ok';
    expect((await harness.request('POST', '/api/v2/playback/start', { body })).status).toBe(201);
  });

  it('still plays when Core has no plan for it (no Now Playing then)', async () => {
    const harness = await startPlayback();
    harness.core.state.planStatus = 409;
    const decision = await started(harness);
    expect(decision.outcome).toBe('playable');
    expect(harness.core.state.activity).toEqual([]);
  });

  it('refuses playback when Core refuses the plan by policy', async () => {
    const harness = await startPlayback();
    harness.core.state.planStatus = 403;
    expectProblem(
      await harness.request('POST', '/api/v2/playback/start', { body: harness.startBody() }),
      403,
      'permission_denied'
    );
  });
});

describe('Silo playback media', () => {
  it('proxies Range requests as the owner with 206 and the media headers', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    const answer = await harness.request('GET', `/api/v2/stream/${sid}?seek=12.5`, {
      headers: { range: 'bytes=100-1123' },
    });
    expect(answer.status).toBe(206);
    expect(answer.headers['content-range']).toBe(`bytes 100-1123/${MEDIA.length}`);
    expect(answer.headers['content-length']).toBe('1024');
    expect(answer.headers['accept-ranges']).toBe('bytes');
    expect(answer.headers.etag).toBe(ETAG);
    expect(answer.headers['content-type']).toBe('video/mp4');
    expect(answer.headers['set-cookie']).toBeUndefined();
    expect(answer.raw.equals(MEDIA.subarray(100, 1124))).toBe(true);
    const call = harness.core.state.calls.at(-1);
    expect(call).toMatchObject({
      method: 'GET',
      path: `/api/v1/scenes/${SCENE}/renditions/${RENDITION}/media`,
    });
    expect(call.headers.range).toBe('bytes=100-1123');
    expect(call.query).toEqual({});
    expect(call.headers['Velvet-Device-Credential']).toBe(
      Buffer.from('ada:ADA-CODE-1234').toString('base64')
    );
  });

  it('serves the whole file, HEAD and conditional requests', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    const whole = await harness.request('GET', `/api/v2/stream/${sid}`);
    expect(whole.status).toBe(200);
    expect(whole.raw.equals(MEDIA)).toBe(true);
    const head = await harness.request('HEAD', `/api/v2/stream/${sid}`);
    expect(head.status).toBe(200);
    expect(head.headers['content-length']).toBe(String(MEDIA.length));
    expect(head.raw.length).toBe(0);
    expect(harness.core.state.calls.at(-1).method).toBe('HEAD');
    const notModified = await harness.request('GET', `/api/v2/stream/${sid}`, {
      headers: { 'if-none-match': ETAG },
    });
    expect(notModified.status).toBe(304);
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${sid}`, {
        headers: { range: `bytes=${MEDIA.length + 10}-` },
      }),
      416,
      'range_not_satisfiable'
    );
  });

  it('accepts the signed st without a bearer, for this session only', async () => {
    const harness = await startPlayback();
    const decision = await started(harness, { client_features: [] });
    const url = decision.playback_plan.stream.url;
    const signed = await harness.request('GET', url, {
      user: null,
      headers: { range: 'bytes=0-9' },
    });
    expect(signed.status).toBe(206);
    expect(signed.raw.equals(MEDIA.subarray(0, 10))).toBe(true);
    // Core is still asked as the owner.
    expect(harness.core.state.calls.at(-1).headers['Velvet-Device-Credential']).toBe(
      Buffer.from('ada:ADA-CODE-1234').toString('base64')
    );

    const other = await started(harness, { client_features: [] });
    const token = url.split('?st=')[1];
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${other.session_id}?st=${token}`, {
        user: null,
      }),
      401,
      'invalid_token'
    );
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${decision.session_id}?st=x.y`, { user: null }),
      401,
      'invalid_token'
    );

    // After a gateway restart the session's sealed app password reaches Core as the owner.
    await harness.restart();
    const afterRestart = await harness.request('GET', url, {
      user: null,
      headers: { range: 'bytes=10-19' },
    });
    expect(afterRestart.status).toBe(206);
    expect(afterRestart.raw.equals(MEDIA.subarray(10, 20))).toBe(true);
    expect(harness.core.state.calls.at(-1).headers['Velvet-Device-Credential']).toBe(
      Buffer.from('ada:ADA-CODE-1234').toString('base64')
    );
  });

  it('keeps sessions to their owner and answers problems', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${sid}`, { user: 'user-bob' }),
      404,
      'not_found'
    );
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${sid}`, { user: null }),
      401,
      'authentication_required'
    );
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${sid.toUpperCase()}`),
      404,
      'not_found'
    );
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${crypto.randomUUID()}`),
      404,
      'not_found'
    );
    harness.core.state.media = 'deny';
    expectProblem(await harness.request('GET', `/api/v2/stream/${sid}`), 403, 'permission_denied');
  });

  it('answers 410 once the session stopped or expired', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness, { client_features: [] });
    const signed = (
      await harness.request('POST', '/api/v2/playback/start', {
        body: harness.startBody({ client_features: [] }),
      })
    ).json;
    expect((await stop(harness, sid)).status).toBe(200);
    expectProblem(
      await harness.request('GET', `/api/v2/stream/${sid}`),
      410,
      'playback_session_ended'
    );
    harness.clock.advance(7 * 3600);
    expectProblem(
      await harness.request('GET', signed.playback_plan.stream.url, { user: null }),
      410,
      'playback_session_ended'
    );
  });

  it('cancels the Core read when the player hangs up', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    harness.core.state.media = 'slow';
    expect(await harness.readAndHangUp(`/api/v2/stream/${sid}`)).toBe(200);
    await vi.waitFor(() => expect(harness.core.state.slowCancelled).toBe(true), { timeout: 2000 });
  });
});

describe('Silo playback progress', () => {
  it('applies higher sequences and echoes the accepted sample (Android receipt rules)', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    const first = await progress(harness, sid, { sequence: 1, position: 130.25 });
    expect(first.status).toBe(200);
    expect(first.json).toEqual({
      outcome: 'applied',
      accepted: { sequence: 1, position: 130.25, is_paused: false },
    });

    const replay = await progress(harness, sid, { sequence: 1, position: 130.25 });
    expect(replay.json).toEqual({
      outcome: 'replayed',
      accepted: { sequence: 1, position: 130.25, is_paused: false },
    });
    expectProblem(
      await progress(harness, sid, { sequence: 1, position: 99 }),
      409,
      'progress_conflict'
    );

    const ahead = await progress(harness, sid, { sequence: 5, position: 90, is_paused: true });
    expect(ahead.json.outcome).toBe('applied');
    const stale = await progress(harness, sid, { sequence: 3, position: 140 });
    expect(stale.status).toBe(200);
    expect(stale.json).toEqual({
      outcome: 'stale_sample',
      accepted: { sequence: 5, position: 90, is_paused: true },
    });
    expect(stale.json.accepted.sequence).toBeGreaterThanOrEqual(3);
  });

  it('writes Velvet resume and Now Playing, throttled, with the clear generation', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    const { state } = harness.core;
    await progress(harness, sid, { sequence: 1, position: 130 });
    expect(state.resume).toEqual({ positionMs: 130_000, durationMs: DURATION_MS });
    const resumeCall = harness.core.state.calls.find(
      (call) => call.method === 'PUT' && call.path.endsWith('/resume')
    );
    expect(resumeCall.query.clearGeneration).toBe('3');
    expect(state.activity.at(-1)).toMatchObject({
      kind: 'progress',
      sequence: 2,
      positionMs: 130_000,
    });

    harness.clock.advance(4);
    await progress(harness, sid, { sequence: 2, position: 134 });
    expect(state.resumeWrites).toHaveLength(1);
    harness.clock.advance(4);
    await progress(harness, sid, { sequence: 3, position: 138, is_paused: true });
    expect(state.resumeWrites).toHaveLength(2);
    harness.clock.advance(11);
    await progress(harness, sid, { sequence: 4, position: 138, is_paused: true });
    expect(state.resumeWrites).toHaveLength(3);
    expect(state.activity.map((event) => event.sequence)).toEqual([1, 2, 3, 4]);
  });

  it('drops a write Core refuses for a clear and uses the new generation next', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    harness.core.state.generations = { resume: 4, history: 5 };
    await progress(harness, sid, { sequence: 1, position: 130 });
    expect(harness.core.state.resumeWrites).toHaveLength(0);
    harness.clock.advance(11);
    await progress(harness, sid, { sequence: 2, position: 141 });
    expect(harness.core.state.resume).toEqual({ positionMs: 141_000, durationMs: DURATION_MS });
  });

  it('refuses unknown, foreign or malformed progress', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    expectProblem(
      await progress(harness, crypto.randomUUID(), { sequence: 1, position: 1 }),
      404,
      'not_found'
    );
    expectProblem(
      await progress(harness, sid, { sequence: 1, position: 1 }, { user: 'user-bob' }),
      404,
      'not_found'
    );
    expectProblem(
      await progress(harness, sid, { sequence: 0, position: 1 }),
      422,
      'validation_failed'
    );
    expectProblem(
      await progress(harness, sid, { sequence: 1, position: -1 }),
      422,
      'validation_failed'
    );
    expectProblem(
      await harness.request('POST', `/api/v2/playback/${sid}/progress`, {
        body: { installation_id: 'elsewhere', sequence: 1, position: 1, is_paused: false },
      }),
      409,
      'installation_changed'
    );
  });
});

describe('Silo playback stop', () => {
  it('stops once: final resume, history, Now Playing ended; repeats replay', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    await progress(harness, sid, { sequence: 1, position: 200 });
    const stopId = crypto.randomUUID();
    const answer = await stop(harness, sid, {
      stop_id: stopId,
      sequence: 2,
      position: 250.5,
      is_paused: true,
    });
    expect(answer.status).toBe(200);
    expect(answer.json).toEqual({
      outcome: 'stopped',
      stop_id: stopId,
      accepted: { sequence: 2, position: 250.5, is_paused: true },
    });
    const { state } = harness.core;
    expect(state.resume).toEqual({ positionMs: 250_500, durationMs: DURATION_MS });
    expect(state.history.at(-1)).toMatchObject({ plays: 0, watchedSeconds: 250.5 });
    expect(state.activity.at(-1)).toMatchObject({ kind: 'stopped', positionMs: 250_500 });
    expect(state.revoked).toEqual([CORE_SESSION]);

    const again = await stop(harness, sid, { stop_id: crypto.randomUUID() });
    expect(again.status).toBe(200);
    expect(again.json).toEqual({
      outcome: 'replayed',
      stop_id: stopId,
      accepted: { sequence: 2, position: 250.5, is_paused: true },
    });
    expect(state.revoked).toHaveLength(1);
    expectProblem(await progress(harness, sid, { sequence: 3, position: 251 }), 404, 'not_found');
  });

  it('marks the scene watched near the end: the resume point goes', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    const answer = await stop(harness, sid, { sequence: 1, position: 560 });
    expect(answer.json.outcome).toBe('stopped');
    expect(harness.core.state.resume).toBe('deleted');
    expect(harness.core.state.history.at(-1)).toMatchObject({ plays: 0, watchedSeconds: 560 });
  });

  it('refuses a foreign or unknown session and a malformed stop', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness);
    expectProblem(await stop(harness, sid, {}, { user: 'user-bob' }), 404, 'not_found');
    expectProblem(await stop(harness, crypto.randomUUID()), 404, 'not_found');
    expectProblem(await stop(harness, sid, { stop_id: 'nope' }), 422, 'validation_failed');
    expectProblem(await stop(harness, sid, { position: 3 }), 422, 'validation_failed');
  });
});

describe('Silo playback replan, route events, offline progress', () => {
  it('replans a seek with the same plan at the new position', async () => {
    const harness = await startPlayback();
    const { session_id: sid, playback_plan: plan } = await started(harness);
    const answer = await harness.request('POST', `/api/v2/playback/${sid}/replan`, {
      body: {
        installation_id: SERVER_ID,
        operation: 'seek_reanchor',
        plan_attempt_key: plan.plan_attempt_key,
        attempted_plan_keys: [plan.plan_attempt_key],
        position_seconds: 321,
      },
    });
    expect(answer.status).toBe(200);
    expect(answer.json.outcome).toBe('playable');
    expect(answer.json.playback_plan.timeline.player_start_seconds).toBe(321);
    expect(answer.json.playback_plan.stream.url).toBe(plan.stream.url);
  });

  it('ends recovery from a failure of the only plan instead of looping', async () => {
    const harness = await startPlayback();
    const { session_id: sid, playback_plan: plan } = await started(harness);
    const answer = await harness.request('POST', `/api/v2/playback/${sid}/replan`, {
      body: {
        installation_id: SERVER_ID,
        operation: 'failure_recovery',
        failure: { classification: 'decode' },
        plan_attempt_key: plan.plan_attempt_key,
        attempted_plan_keys: [plan.plan_attempt_key],
        position_seconds: 10,
      },
    });
    expect(answer.status).toBe(200);
    expect(answer.json).toMatchObject({
      outcome: 'adaptation_unavailable',
      session_id: sid,
      terminal: { reason: expect.any(String), message: expect.any(String), retryable: false },
    });
  });

  it('accepts route events with 202', async () => {
    const harness = await startPlayback();
    const answer = await harness.request('POST', '/api/v2/playback/route-events', {
      body: { installation_id: SERVER_ID, event_id: 'evt-1', kind: 'rebuffer' },
    });
    expect(answer.status).toBe(202);
    expect(answer.json).toEqual({ event_id: 'evt-1', outcome: 'accepted' });
  });

  it('writes offline progress to Velvet resume', async () => {
    const harness = await startPlayback();
    const answer = await harness.request('POST', '/api/v2/sync/progress', {
      body: {
        items: [
          { media_item_id: `movie-${SCENE}`, position_ms: 42_000, duration_ms: 0 },
          { media_item_id: 'movie-tmdb-1', position_ms: 1, duration_ms: 0 },
        ],
      },
    });
    expect(answer.status).toBe(200);
    expect(answer.json.summary).toEqual({ total: 2, succeeded: 1, failed: 1 });
    expect(answer.json.items[0]).toEqual({
      index: 0,
      media_item_id: `movie-${SCENE}`,
      status: 'success',
    });
    expect(answer.json.items[1]).toMatchObject({
      index: 1,
      status: 'failure',
      failure: { status: 404 },
    });
    expect(harness.core.state.resume).toEqual({ positionMs: 42_000, durationMs: DURATION_MS });
  });

  it('never logs credentials, tokens or addresses', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness, { client_features: [] });
    harness.core.state.generations = { resume: 9, history: 9 };
    await progress(harness, sid, { sequence: 1, position: 1 });
    harness.core.state.media = 'deny';
    await harness.request('POST', '/api/v2/playback/start', { body: harness.startBody() });
    const text = logged(harness.logger);
    for (const secret of SECRET_VALUES) expect(text).not.toContain(secret);
    expect(text).not.toContain('st=');
    const stored = JSON.stringify(harness.store.rawValues());
    expect(stored).not.toContain('ADA-CODE-1234');
  });
});

// A client playback context as Android sends it: originals in mp4/mkv/webm with H.264/HEVC + AAC, and HLS.
const androidContext = (overrides = {}) => ({
  protocol_version: 3,
  form_factor: 'phone',
  deliveries: {
    original_http: {
      enabled: true,
      supported_on_device: true,
      containers: ['mp4', 'm4v', 'mov', 'webm', 'mkv', 'matroska'],
      video_codecs: ['h264', 'hevc', 'vp9'],
      audio_decode_codecs: ['aac', 'opus', 'ac3'],
    },
    hls: {
      enabled: true,
      supported_on_device: true,
      containers: ['m3u8', 'hls'],
      video_codecs: ['hevc', 'h264'],
      audio_decode_codecs: ['aac', 'ac3', 'dts'],
    },
    ...overrides,
  },
});

const aviScene = (harness) => {
  harness.core.state.scene = sceneDocument('avi');
  const rendition = harness.core.state.scene.editions[0].presentations[0].renditions[0];
  rendition.videoCodec = 'mpeg4';
  rendition.audioCodec = 'mp3';
};

const hlsPlans = (harness) =>
  harness.core.state.calls.filter(
    (call) =>
      call.method === 'POST' &&
      call.path.endsWith('/playback-plans') &&
      call.body.capabilities.containers.includes('hls')
  );

const replan = (harness, sid, plan, body = {}) =>
  harness.request('POST', `/api/v2/playback/${sid}/replan`, {
    body: {
      installation_id: SERVER_ID,
      operation: 'failure_recovery',
      failure: { classification: 'decode' },
      plan_attempt_key: plan.plan_attempt_key,
      attempted_plan_keys: [plan.plan_attempt_key],
      position_seconds: 42,
      ...body,
    },
  });

describe('Silo playback over HLS', () => {
  it('plays the original when the client plays its container and codecs', async () => {
    const harness = await startPlayback();
    const decision = await started(harness, { client_playback_context: androidContext() });
    expect(decision.playback_plan.delivery).toBe('original_http');
    expect(hlsPlans(harness)).toHaveLength(0);
  });

  it('hands a file the client cannot play to Core as HLS: a transcode plan', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    const decision = await started(harness, { client_playback_context: androidContext() });
    const plan = decision.playback_plan;
    expect(plan).toMatchObject({
      delivery: 'server_transcode_hls',
      decision_reason: 'codec_requires_transcode',
      stream: {
        url: `/api/v2/playback/transcode/${decision.session_id}/master.m3u8`,
        protocol: 'hls',
        container: 'hls',
        mime_type: 'application/vnd.apple.mpegurl',
        headers: {},
        header_refresh: 'none',
      },
      effective_recipe: { video_codec: 'h264', audio_codec: 'aac', dynamic_range: 'sdr' },
      timeline: { player_start_seconds: 120, can_seek_anywhere: true },
      runtime_corrections: [],
      source: { container: 'avi', video_codec: 'mpeg4', audio_codec: 'mp3' },
    });
    expect(plan.transformations.map((item) => [item.name, item.executor])).toEqual([
      ['video_to_h264', 'server'],
      ['audio_to_aac', 'server'],
    ]);
    // Core is asked for HLS only, H.264 first, with the codecs the client's HLS player decodes.
    const [call] = hlsPlans(harness);
    expect(call.body).toMatchObject({ renditionId: RENDITION, startPositionMs: 120_000 });
    expect(call.body.capabilities).toMatchObject({
      containers: ['hls'],
      videoCodecs: ['h264', 'hevc'],
      audioCodecs: ['aac', 'ac3'],
      allowRemux: true,
      allowTranscode: true,
    });
    // The original's policy check and direct plan are skipped; Now Playing follows the HLS session.
    expect(harness.core.state.calls.some((c) => c.path.endsWith('/media'))).toBe(false);
    expect(harness.core.state.activity[0]).toMatchObject({
      kind: 'started',
      session: HLS_SESSIONS[0],
    });
  });

  it('names a remux when Core only repackages', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    harness.core.state.hlsIntent = 'remux';
    const { playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    expect(plan.delivery).toBe('server_remux_hls');
    expect(plan.transformations).toEqual([]);
  });

  it('serves the master, playlists and segments with rewritten URLs (header auth: bare)', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    const { session_id: sid, playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    const master = await harness.request('GET', plan.stream.url);
    expect(master.status).toBe(200);
    expect(master.headers['content-type']).toMatch(/mpegurl/);
    const base = `/api/v2/playback/transcode/${sid}/segment`;
    expect(master.raw.toString()).toBe(
      `#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1200000\n${base}/MediaPl4yl1st\n`
    );
    const media = await harness.request('GET', `${base}/MediaPl4yl1st`);
    expect(media.raw.toString()).toContain(`#EXT-X-MAP:URI="${base}/In1t_seg"`);
    expect(media.raw.toString()).toContain(`\n${base}/Seg-0001\n`);
    expect(media.raw.toString()).not.toContain('/api/v1/');
    const segment = await harness.request('GET', `${base}/Seg-0001`);
    expect(segment.status).toBe(200);
    expect(segment.raw.equals(SEGMENT)).toBe(true);
    const call = harness.core.state.calls.at(-1);
    expect(call.path).toBe(`/api/v1/playback-sessions/${HLS_SESSIONS[0]}/resources/Seg-0001`);
    expect(call.headers['Velvet-Device-Credential']).toBe(
      Buffer.from('ada:ADA-CODE-1234').toString('base64')
    );
    expectProblem(await harness.request('GET', `${base}/..`), 404, 'not_found');
    expectProblem(await harness.request('GET', `${base}/Nope`), 404, 'not_found');
    expectProblem(
      await harness.request('GET', plan.stream.url, { user: 'user-bob' }),
      404,
      'not_found'
    );
  });

  it('signs every playlist entry for clients without header-authenticated media', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    const { playback_plan: plan } = await started(harness, {
      client_features: [],
      client_playback_context: androidContext(),
    });
    expect(plan.stream.url).toMatch(/\/master\.m3u8\?st=/);
    const master = await harness.request('GET', plan.stream.url, { user: null });
    expect(master.status).toBe(200);
    const variant = master.raw.toString().split('\n')[2];
    expect(variant).toMatch(/\/segment\/MediaPl4yl1st\?st=/);
    const media = await harness.request('GET', variant, { user: null });
    const segmentUrl = media.raw
      .toString()
      .split('\n')
      .find((line) => line.includes('/Seg-0001'));
    expect(segmentUrl).toMatch(/\?st=/);
    const segment = await harness.request('GET', segmentUrl, { user: null });
    expect(segment.status).toBe(200);
  });

  it('keeps the HLS routes to HLS sessions', async () => {
    const harness = await startPlayback();
    const { session_id: sid } = await started(harness, {
      client_playback_context: androidContext(),
    });
    expectProblem(
      await harness.request('GET', `/api/v2/playback/transcode/${sid}/master.m3u8`),
      404,
      'not_found'
    );
  });

  it('uses HLS when the policy refuses the original file', async () => {
    const harness = await startPlayback();
    harness.core.state.media = 'deny';
    const { playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    expect(plan.delivery).toBe('server_transcode_hls');
  });

  it('falls back to the original when Core has no HLS route', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    harness.core.state.hlsIntent = 'none';
    const { playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    expect(plan.delivery).toBe('original_http');
  });

  it('replans a failed original onto HLS from the failure position', async () => {
    const harness = await startPlayback();
    const { session_id: sid, playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    expect(plan.delivery).toBe('original_http');
    const answer = await replan(harness, sid, plan);
    expect(answer.status).toBe(200);
    expect(answer.json.outcome).toBe('playable');
    const next = answer.json.playback_plan;
    expect(next.delivery).toBe('server_transcode_hls');
    expect(next.plan_attempt_key).not.toBe(plan.plan_attempt_key);
    expect(next.timeline.player_start_seconds).toBe(42);
    expect(hlsPlans(harness)[0].body.startPositionMs).toBe(42_000);
    expect(harness.core.state.revoked).toEqual([CORE_SESSION]);
    const master = await harness.request('GET', next.stream.url);
    expect(master.status).toBe(200);
  });

  it('replaces a failed package twice, then ends recovery', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    const first = await started(harness, { client_playback_context: androidContext() });
    const sid = first.session_id;
    let plan = first.playback_plan;
    for (const expected of [HLS_SESSIONS[1], HLS_SESSIONS[2]]) {
      const answer = await replan(harness, sid, plan);
      expect(answer.json.outcome).toBe('playable');
      expect(answer.json.playback_plan.plan_attempt_key).not.toBe(plan.plan_attempt_key);
      plan = answer.json.playback_plan;
      expect(harness.core.state.activity.at(-1).session).toBe(expected);
    }
    const last = await replan(harness, sid, plan);
    expect(last.json).toMatchObject({
      outcome: 'adaptation_unavailable',
      terminal: { reason: 'no_compatible_route', retryable: false },
    });
  });

  it('starts a new package for a seek before the transcode began, not after', async () => {
    const harness = await startPlayback();
    aviScene(harness);
    const { session_id: sid, playback_plan: plan } = await started(harness, {
      client_playback_context: androidContext(),
    });
    const seek = (position) =>
      replan(harness, sid, plan, {
        operation: 'seek_reanchor',
        failure: undefined,
        position_seconds: position,
      });
    const later = await seek(300);
    expect(later.json.playback_plan.plan_attempt_key).toBe(plan.plan_attempt_key);
    const earlier = await seek(30);
    expect(earlier.json.playback_plan.plan_attempt_key).not.toBe(plan.plan_attempt_key);
    expect(hlsPlans(harness).map((call) => call.body.startPositionMs)).toEqual([120_000, 30_000]);
  });
});

describe('Silo file index', () => {
  it('hands out file ids that resolve to rendition, scene and library', async () => {
    const values = new Map();
    let counter = 0;
    const store = {
      get: async (key) => (values.has(key) ? JSON.parse(values.get(key)) : null),
      set: async (key, value) => values.set(key, JSON.stringify(value)),
      setIfAbsent: async (key, value) =>
        values.has(key) ? false : (values.set(key, String(value)), true),
      incr: async () => (counter += 1),
    };
    const ids = createIdMap({ store });
    const files = createFileIndex({ store, ids });
    const fileId = await files.fileIdFor({
      renditionId: RENDITION.toUpperCase(),
      sceneId: SCENE,
      libraryId: LIBRARY,
    });
    expect(fileId).toBe('1');
    expect(await files.fileIdFor({ renditionId: RENDITION, sceneId: SCENE })).toBe('1');
    expect(await files.resolve('1')).toEqual({
      fileId: '1',
      renditionId: RENDITION,
      sceneId: SCENE,
      libraryId: LIBRARY,
    });
    const bare = await ids.toDecimal('file', '0a2b3c4d-0000-4000-8000-000000000001');
    expect(await files.resolve(bare)).toMatchObject({ sceneId: '', libraryId: '' });
    expect(await files.resolve('77')).toBeNull();
    await expect(files.fileIdFor({ renditionId: 'x', sceneId: SCENE })).rejects.toThrow(TypeError);
  });
});

describe('Silo playback in the façade router', () => {
  it('mounts the routes behind the client sign-in', async () => {
    try {
      const facade = await startFacade();
      for (const [method, path] of [
        ['GET', '/api/v2/playback/capabilities'],
        ['POST', '/api/v2/playback/start'],
        ['GET', `/api/v2/stream/${crypto.randomUUID()}`],
        ['DELETE', `/api/v2/playback/${crypto.randomUUID()}`],
      ]) {
        const answer = await facade.request(method, path);
        expect([method, path, answer.status]).toEqual([method, path, 401]);
        expect(answer.headers['content-type']).toMatch(/^application\/problem\+json/);
      }
    } finally {
      await closeFacades();
    }
  });
});
