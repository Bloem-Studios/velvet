import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import schema from '../../../platform/velvet/fixtures/problem-report-schema.json';
import {
  DIAGNOSTIC_EVENTS,
  EVENTS_VERSION,
  errorClassOf,
  installDiagnosticsCapture,
  logDiagnosticEvent,
  notePlaybackSession,
  notePlaybackState,
  recordDiagnosticError,
  resetDiagnostics,
  snapshotErrors,
  snapshotLogs,
  snapshotPlayback,
  type DiagnosticEventFields,
} from '../diagnosticsLog';
import { buildTextParts, defaultPartSelection } from '../reportParts';
import { setDiscreetMode } from '../../discreet/discreetMode';
import { observeOfflineAccount, retireOfflineAccount } from '../../user-data/accountState';
import {
  installProblemReportAccountWatch,
  resetProblemReportAccountWatch,
} from '../problemReportAccount';
import { accountEpoch } from '../../user-data/accountState';

// The console is stubbed once, before the capture wraps it (it wraps once per page).
const consoleWarn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);

const signIn = (name: string) => {
  observeOfflineAccount(`oidc\0https://issuer.example\0${name}`, name[0].repeat(64));
  // Each test starts as a fresh page load would, signed in as name.
  resetProblemReportAccountWatch();
};

const SESSION = '0195f3a2-1111-7000-8000-000000000001';
// The owner's example of what a console line may hold.
const LINE = 'password=hunter2 at alice:pw@10.0.0.1';
const FORBIDDEN = ['hunter2', 'alice', '10.0.0.1', 'password', 'pw@'];

beforeEach(() => {
  installProblemReportAccountWatch();
  signIn('alice');
});

afterEach(() => {
  vi.useRealTimers();
  resetDiagnostics();
  setDiscreetMode(false);
});

describe('diagnostics rings keep structured entries only', () => {
  it('stores no text from a console error, however much it holds', () => {
    installDiagnosticsCapture();
    console.error(LINE);
    console.error(new Error(LINE), { headers: { authorization: 'Bearer abcdefghijklmnop' } });
    expect(consoleError).toHaveBeenCalledWith(LINE);
    const stored = JSON.stringify(snapshotLogs());
    for (const secret of FORBIDDEN) expect(stored).not.toContain(secret);
    // What is kept: that the console had two errors this minute.
    expect(snapshotLogs().entries).toEqual([
      expect.objectContaining({
        event: 'console.error',
        level: 'error',
        source: 'console',
        fields: { count: 2 },
      }),
    ]);
    // And the parts Send would send hold none of it either.
    const parts = buildTextParts('2026.11.19');
    for (const text of Object.values(parts))
      for (const secret of FORBIDDEN) expect(text).not.toContain(secret);
  });

  it('counts console warnings apart from errors, one entry a minute', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-11-19T10:00:05Z'));
    installDiagnosticsCapture();
    console.warn('a');
    console.warn('b');
    console.error('c');
    console.warn('d');
    vi.setSystemTime(new Date('2026-11-19T10:01:00Z'));
    console.warn('e');
    expect(snapshotLogs().entries.map((entry) => [entry.event, entry.fields.count])).toEqual([
      ['console.warning', 2],
      ['console.error', 1],
      ['console.warning', 1],
      ['console.warning', 1],
    ]);
    expect(consoleWarn).toHaveBeenCalledTimes(4);
  });

  it('keeps an unhandled error class from the known list only, never its message', () => {
    installDiagnosticsCapture();
    window.dispatchEvent(new ErrorEvent('error', { error: new TypeError(LINE), message: LINE }));
    class SecretLeakError extends Error {
      name = 'SecretLeakError';
    }
    window.dispatchEvent(new ErrorEvent('error', { error: new SecretLeakError(LINE) }));
    const rejection = new Event('unhandledrejection') as Event & { reason: unknown };
    rejection.reason = new DOMException(LINE, 'AbortError');
    window.dispatchEvent(rejection);
    expect(snapshotErrors().entries.map(({ code, errorClass }) => [code, errorClass])).toEqual([
      ['uncaught_error', 'TypeError'],
      ['uncaught_error', 'other'],
      ['unhandled_rejection', 'AbortError'],
    ]);
    const stored = JSON.stringify([snapshotLogs(), snapshotErrors()]);
    for (const secret of FORBIDDEN) expect(stored).not.toContain(secret);
    expect(errorClassOf('a string')).toBe('other');
    expect(errorClassOf({ name: 'RangeError' })).toBe('RangeError');
  });

  it('keeps an API error as code, status, route pattern and request id', () => {
    recordDiagnosticError({
      source: 'server',
      code: 'internal_error',
      status: 500,
      requestId: '6f1c2a9e8b7d4c3f2e1d0c9b8a7f6e5d',
      route: 'GET /api/v1/scenes/{sceneId}',
    });
    // A concrete path, a bad request id, text for a code: left out.
    recordDiagnosticError({
      source: 'server',
      code: 'not_found',
      route: 'GET /api/v1/performers/alice@example.com',
      requestId: '10.0.0.1',
    });
    recordDiagnosticError({ source: 'server', code: 'Bearer abcdefgh' });
    expect(snapshotErrors().entries).toEqual([
      expect.objectContaining({
        source: 'server',
        code: 'internal_error',
        status: 500,
        requestId: '6f1c2a9e8b7d4c3f2e1d0c9b8a7f6e5d',
        route: 'GET /api/v1/scenes/{sceneId}',
      }),
      { time: expect.any(String), source: 'server', code: 'not_found' },
    ]);
    expect(snapshotLogs().entries.map((entry) => [entry.event, entry.fields])).toEqual([
      [
        'api.request_failed',
        {
          code: 'internal_error',
          status: 500,
          route: 'GET /api/v1/scenes/{sceneId}',
          requestId: '6f1c2a9e8b7d4c3f2e1d0c9b8a7f6e5d',
        },
      ],
      ['api.request_failed', { code: 'not_found' }],
    ]);
  });

  it('never reports a number an address could hide in', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-11-19T10:00:05Z'));
    installDiagnosticsCapture();
    for (let index = 0; index < 1500; index++) console.warn('x');
    for (let index = 0; index < 5000; index++) logDiagnosticEvent('network.online', {});
    const logs = snapshotLogs();
    // A minute's console count stops at 1,000; the dropped count at the ring's size.
    expect(logs.entries.find((entry) => entry.event === 'console.warning')).toBeUndefined();
    expect(logs.droppedEntries).toBe(2000);
    resetDiagnostics();
    for (let index = 0; index < 1500; index++) console.warn('x');
    expect(snapshotLogs().entries[0].fields.count).toBe(1000);
    // The reviewer's position (127.0.0.1 as a number) is not kept.
    notePlaybackState({ positionMs: 2130706433 });
    notePlaybackState({ playerState: 'playing', positionMs: 120000 });
    expect(snapshotPlayback().current).toEqual({ playerState: 'playing', positionMs: 120000 });
    notePlaybackState({ positionMs: 2130706433 });
    expect(snapshotPlayback().current.positionMs).toBe(120000);
  });

  it('keeps at most 2,000 log entries and 50 errors', () => {
    for (let index = 0; index < 2100; index++) logDiagnosticEvent('network.online', {});
    for (let index = 0; index < 60; index++)
      recordDiagnosticError({ source: 'player', code: 'timed_out' });
    const logs = snapshotLogs();
    expect(logs.entries).toHaveLength(2000);
    expect(logs.droppedEntries).toBeGreaterThan(0);
    expect(logs.eventsVersion).toBe(schema.version);
    expect(snapshotErrors().entries).toHaveLength(50);
  });

  it('notes playback by ids only, and a failure by its code', () => {
    notePlaybackSession({
      sessionId: SESSION,
      sceneId: 'scene-9',
      renditionId: 'r-1',
      intent: 'transcode',
    });
    notePlaybackState({ playerState: 'failed', lastError: 'conversion_failed' });
    notePlaybackState({ lastError: 'Cannot play /Users/alice/clip.mp4' });
    expect(snapshotPlayback()).toMatchObject({
      current: { sessionId: SESSION, playerState: 'failed', lastError: 'conversion_failed' },
      recentSessions: [{ sessionId: SESSION, sceneId: 'scene-9', intent: 'transcode' }],
    });
    expect(snapshotLogs().entries.map((entry) => [entry.event, entry.fields])).toEqual([
      ['playback.session_started', { intent: 'transcode' }],
    ]);
  });

  it('defines exactly the events and fields of the shared schema', () => {
    const typed: Record<keyof DiagnosticEventFields, true> = {
      'api.request_failed': true,
      'api.network_failed': true,
      'playback.session_started': true,
      'playback.start_failed': true,
      'player.media_error': true,
      'player.recovery_started': true,
      'player.recovery_failed': true,
      'app.uncaught_error': true,
      'app.unhandled_rejection': true,
      'console.warning': true,
      'console.error': true,
      'network.offline': true,
      'network.online': true,
    };
    expect(Object.keys(typed).sort()).toEqual(Object.keys(schema.events).sort());
    // The rings' own event table is the schema's, source, level and version alike.
    expect(EVENTS_VERSION).toBe(schema.version);
    for (const [name, event] of Object.entries(schema.events))
      expect(DIAGNOSTIC_EVENTS[name as keyof typeof DIAGNOSTIC_EVENTS], name).toEqual({
        source: event.source,
        level: event.level,
      });
    expect(schema.fieldTypes.errorClass.enum).toEqual(
      expect.arrayContaining(['TypeError', 'AbortError', 'other'])
    );
  });
});

describe('report parts', () => {
  it('starts with screenshot and playback off in discreet mode, on otherwise', () => {
    expect(defaultPartSelection(false)).toEqual({
      device: true,
      logs: true,
      errors: true,
      playback: true,
      screenshot: true,
    });
    expect(defaultPartSelection(true)).toMatchObject({
      playback: false,
      screenshot: false,
      logs: true,
    });
  });

  it('reads the real discreet mode setting by default', () => {
    setDiscreetMode(true);
    expect(defaultPartSelection()).toMatchObject({ playback: false, screenshot: false });
    setDiscreetMode(false);
    expect(defaultPartSelection()).toMatchObject({ playback: true, screenshot: true });
  });

  it('previews exactly the typed JSON Send would send for every text part', () => {
    installDiagnosticsCapture();
    console.warn(LINE);
    recordDiagnosticError({ source: 'player', code: 'timed_out' });
    const scene = '9a3e5c2b-7d4f-4a8e-9b6c-2d5e8f3a7b9c';
    notePlaybackSession({ sessionId: SESSION, sceneId: scene });
    const parts = buildTextParts('2026.11.19');
    for (const text of Object.values(parts)) {
      expect(() => JSON.parse(text)).not.toThrow();
      for (const secret of FORBIDDEN) expect(text).not.toContain(secret);
    }
    const device = JSON.parse(parts.device);
    expect(device).toMatchObject({ platform: 'web', appVersion: '2026.11.19', deviceClass: 'web' });
    // Never the user agent string or a build.
    expect(device.userAgent).toBeUndefined();
    expect(JSON.parse(parts.playback).current.sceneId).toBe(scene);
    expect(JSON.parse(parts.logs).entries.map((entry: { event: string }) => entry.event)).toEqual([
      'console.warning',
      'playback.start_failed',
      'playback.session_started',
    ]);
    expect(JSON.parse(parts.errors).entries).toEqual([
      { time: expect.any(String), source: 'player', code: 'timed_out' },
    ]);
  });
});

describe('diagnostics belong to the account signed in now', () => {
  it('are cleared when the account changes, signs out or is denied', () => {
    installDiagnosticsCapture();
    for (const end of [
      () => signIn('bob'),
      () => retireOfflineAccount(),
      () => window.dispatchEvent(new Event('velvet-account-denied')),
    ]) {
      signIn('alice');
      console.warn('alice was here');
      recordDiagnosticError({ source: 'player', code: 'timed_out' });
      notePlaybackSession({ sessionId: SESSION, sceneId: 'scene-a' });
      expect(snapshotLogs().entries.length).toBeGreaterThan(0);
      end();
      expect(snapshotLogs().entries).toEqual([]);
      expect(snapshotErrors().entries).toEqual([]);
      expect(snapshotPlayback()).toEqual({ current: {}, recentSessions: [] });
    }
  });

  it('never takes in output from work started for the earlier account', () => {
    const before = accountEpoch();
    signIn('bob');
    recordDiagnosticError({ source: 'server', code: 'late', epoch: before });
    notePlaybackSession({ sessionId: SESSION, sceneId: 'alice-scene', epoch: before });
    logDiagnosticEvent('player.recovery_failed', {}, before);
    expect(snapshotErrors().entries).toEqual([]);
    expect(snapshotPlayback().recentSessions).toEqual([]);
    expect(snapshotLogs().entries).toEqual([]);
  });

  it('never files the old account console output under the next, however late it comes', () => {
    vi.useFakeTimers();
    installDiagnosticsCapture();
    signIn('alice');
    console.warn('alice is here');
    expect(snapshotLogs().entries.map((entry) => entry.event)).toEqual(['console.warning']);
    // Bob signs in; a timer Alice's work set fires 2.1 s later.
    observeOfflineAccount('oidc\0https://issuer.example\0bob', 'b'.repeat(64));
    vi.advanceTimersByTime(2_100);
    console.warn('late alice warning');
    vi.advanceTimersByTime(60 * 60_000);
    console.error('still untagged, an hour on');
    expect(snapshotLogs().entries).toEqual([]);
    // Output Velvet tags with the epoch it started in is Bob's, and is kept.
    recordDiagnosticError({ source: 'server', code: 'bob_error', epoch: accountEpoch() });
    expect(snapshotErrors().entries.map((entry) => entry.code)).toEqual(['bob_error']);
    expect(consoleWarn).toHaveBeenCalledTimes(2);
    expect(consoleError).toHaveBeenCalledTimes(1);
  });

  it('counts console output on the first sign-in of a page, never before the account is known', () => {
    installDiagnosticsCapture();
    retireOfflineAccount();
    resetProblemReportAccountWatch();
    console.warn('nobody is signed in');
    expect(snapshotLogs().entries).toEqual([]);
    observeOfflineAccount('oidc\0https://issuer.example\0carol', 'c'.repeat(64));
    console.warn('carol now');
    expect(snapshotLogs().entries.map((entry) => entry.fields)).toEqual([{ count: 1 }]);
  });
});
