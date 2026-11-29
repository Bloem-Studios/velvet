import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  buildBrowserRequestLogEntry,
  buildViewportBeaconLogEntry,
  logBrowserRequest,
  logViewportBeacon,
} from './deovr-request-logging.js';

describe('buildBrowserRequestLogEntry', () => {
  it('collects viewport metadata and browser identifiers from the request', () => {
    const entry = buildBrowserRequestLogEntry(
      {
        method: 'GET',
        originalUrl: '/deovr/video/42?viewport=905x479',
        path: '/deovr/video/42',
        ip: '127.0.0.1',
        query: {
          viewport: '905x479',
          screen: '1832x1920',
          dpr: '1.25',
        },
        headers: {
          'user-agent': 'DeoVR Quest',
          'sec-ch-ua': '"Chromium";v="135"',
          'sec-ch-ua-platform': '"Android"',
          'sec-ch-ua-mobile': '?1',
        },
      },
      { source: 'router' }
    );

    expect(entry).toEqual({
      source: 'router',
      method: 'GET',
      path: '/deovr/video/42?viewport=905x479&screen=1832x1920&dpr=1.25',
      ip: '127.0.0.1',
      userAgent: 'DeoVR Quest',
      browserHints: {
        secChUa: '"Chromium";v="135"',
        secChUaPlatform: '"Android"',
        secChUaMobile: '?1',
      },
      clientViewport: '905x479',
      clientScreen: '1832x1920',
      clientDpr: '1.25',
    });
  });

  it('falls back to null when client metadata is missing', () => {
    const entry = buildBrowserRequestLogEntry({
      method: 'POST',
      path: '/deovr',
      ip: '10.0.0.5',
      query: {},
      headers: {},
    });

    expect(entry.clientViewport).toBeNull();
    expect(entry.clientScreen).toBeNull();
    expect(entry.clientDpr).toBeNull();
    expect(entry.userAgent).toBe('');
    expect(entry.browserHints).toEqual({
      secChUa: null,
      secChUaPlatform: null,
      secChUaMobile: null,
    });
  });

  it('omits sensitive query params from the logged path', () => {
    const entry = buildBrowserRequestLogEntry({
      method: 'GET',
      originalUrl: '/deovr/video/42?viewport=905x479&token=secret-value',
      path: '/deovr/video/42',
      ip: '127.0.0.1',
      query: {
        viewport: '905x479',
        token: 'secret-value',
      },
      headers: {},
    });

    expect(entry.path).toBe('/deovr/video/42?viewport=905x479');
  });

  it('redacts DeoVR deep-link credentials and media grants from every logged field', () => {
    const entry = buildBrowserRequestLogEntry({
      method: 'GET',
      originalUrl:
        '/deovr/video/42?token=alice%3Aabcd-efgh-jkmn&api_key=k&playSessionId=s.p&dpr=2',
      path: '/deovr/video/42',
      ip: '127.0.0.1',
      query: {
        token: 'alice:abcd-efgh-jkmn',
        api_key: 'k',
        playSessionId: 's.p',
        dpr: '2',
      },
      headers: { 'user-agent': 'DeoVR' },
    });

    const serialized = JSON.stringify(entry);
    expect(entry.path).toBe('/deovr/video/42?dpr=2');
    expect(serialized).not.toContain('abcd-efgh-jkmn');
    expect(serialized).not.toContain('alice');
    expect(serialized).not.toContain('api_key');
    expect(serialized).not.toContain('playSessionId');
  });
});

describe('buildViewportBeaconLogEntry', () => {
  it('keeps only bounded numeric fields from the unauthenticated beacon', () => {
    const entry = buildViewportBeaconLogEntry({
      source: 'spa-entry-beacon',
      path: '/scene/42?token=alice:secret',
      viewport: '905x479',
      screen: '1832x1920',
      dpr: 1.25,
      userAgent: 'DeoVR Quest',
      browserHints: { secChUa: '"Chromium";v="135"' },
    });

    expect(entry).toEqual({
      source: 'spa-entry-beacon',
      viewportWidth: 905,
      viewportHeight: 479,
      screenWidth: 1832,
      screenHeight: 1920,
      dpr: 1.25,
    });
  });

  it('drops malformed, oversized and free-form values', () => {
    expect(
      buildViewportBeaconLogEntry({
        source: 'anything<script>',
        viewport: '99999999x1',
        screen: 'x'.repeat(5000),
        dpr: 'NaN',
      })
    ).toEqual({
      source: 'browser-viewport',
      viewportWidth: null,
      viewportHeight: null,
      screenWidth: null,
      screenHeight: null,
      dpr: null,
    });
  });
});

describe('logBrowserRequest', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(console, 'log').mockImplementation(() => {});
  });

  it('does not log (only actual errors are logged)', () => {
    logBrowserRequest({
      method: 'GET',
      originalUrl: '/deovr/video/42?viewport=905x479',
      ip: '127.0.0.1',
      query: { viewport: '905x479' },
      headers: { 'user-agent': 'DeoVR Quest' },
    });

    expect(console.log).not.toHaveBeenCalled();
  });

  it('prints a structured viewport beacon log entry', () => {
    logViewportBeacon(
      {
        path: '/scene/42',
        viewport: '905x479',
        dpr: 1.25,
      },
      {
        ip: '127.0.0.1',
        headers: {},
      },
      { source: 'spa-beacon' }
    );

    expect(console.log).not.toHaveBeenCalled();
  });
});
