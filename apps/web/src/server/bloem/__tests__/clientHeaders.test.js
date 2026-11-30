// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { matchGatewayRoute } from '../../velvet-gateway-routes.js';
import { createVelvetServerGatewayRequest } from '../../velvet-server-gateway.js';

// Bloem: the gateway tells Core which browser started a playback session. Core trusts these
// headers only from a configured gateway peer; the gateway sets them from its own trusted view
// (req.ip, the browser's User-Agent) on the playback-plan route only, and never forwards a
// browser's own Bloem-Client-* headers.

const ORIGIN = 'https://velvet-server.example';
const PLAYBACK_PLAN = '/api/v1/scenes/scene-1/playback-plans';

const build = (method, originalUrl, { ip = '203.0.113.7', headers = {} } = {}) =>
  createVelvetServerGatewayRequest(
    { method, originalUrl, ip, headers, body: {} },
    ORIGIN,
    'Bearer viewer'
  );

describe('Bloem client headers', () => {
  it('flags the playback-plan route only', () => {
    expect(matchGatewayRoute('POST', PLAYBACK_PLAN).bloemClient).toBe(true);
    expect(matchGatewayRoute('GET', '/api/v1/libraries').bloemClient).toBe(false);
    expect(matchGatewayRoute('GET', '/api/v1/bloem/admin/activity/live').bloemClient).toBe(false);
  });

  it('sends the trusted client address and the browser user agent on a playback plan', () => {
    const request = build('POST', PLAYBACK_PLAN, {
      headers: { 'user-agent': 'Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0' },
    });
    expect(request.headers.get('bloem-client-ip')).toBe('203.0.113.7');
    expect(request.headers.get('bloem-client-ua')).toBe(
      'Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0'
    );
  });

  it('truncates the user agent to 512 characters', () => {
    const request = build('POST', PLAYBACK_PLAN, { headers: { 'user-agent': 'A'.repeat(2000) } });
    expect(request.headers.get('bloem-client-ua')).toBe('A'.repeat(512));
  });

  it('sends the IPv6 /64 address the gateway resolved, as given', () => {
    const request = build('POST', PLAYBACK_PLAN, { ip: '2001:db8:1:2::' });
    expect(request.headers.get('bloem-client-ip')).toBe('2001:db8:1:2::');
  });

  it('omits a header it has no value for', () => {
    const request = build('POST', PLAYBACK_PLAN, { ip: null, headers: {} });
    expect(request.headers.has('bloem-client-ip')).toBe(false);
    expect(request.headers.has('bloem-client-ua')).toBe(false);
  });

  it('sends neither header on a route that is not flagged', () => {
    const request = build('GET', '/api/v1/libraries', {
      headers: { 'user-agent': 'Mozilla/5.0' },
    });
    expect(request.headers.has('bloem-client-ip')).toBe(false);
    expect(request.headers.has('bloem-client-ua')).toBe(false);
  });

  it('never forwards a browser-sent Bloem-Client header on any route', () => {
    const forged = {
      'bloem-client-ip': '198.51.100.99',
      'bloem-client-ua': 'forged-agent',
    };
    const plain = build('GET', '/api/v1/libraries', { headers: forged });
    expect(plain.headers.has('bloem-client-ip')).toBe(false);
    expect(plain.headers.has('bloem-client-ua')).toBe(false);

    const plan = build('POST', PLAYBACK_PLAN, { headers: forged });
    expect(plan.headers.get('bloem-client-ip')).toBe('203.0.113.7');
    expect(plan.headers.has('bloem-client-ua')).toBe(false);

    const unresolved = build('POST', PLAYBACK_PLAN, { ip: null, headers: forged });
    expect(unresolved.headers.has('bloem-client-ip')).toBe(false);
  });
});

describe('Bloem gateway routes', () => {
  it('forwards the activity reads and Stop to administrators, never cached', () => {
    for (const [method, path] of [
      ['GET', '/api/v1/bloem/admin/activity/live'],
      ['DELETE', '/api/v1/bloem/admin/activity/live/session-1'],
      ['GET', '/api/v1/bloem/admin/activity/history?limit=50&completed=true'],
      ['GET', '/api/v1/bloem/admin/activity/accounts'],
    ]) {
      const route = matchGatewayRoute(method, path);
      expect(route?.tier, `${method} ${path}`).toBe('admin');
      expect(route.cacheable).toBe(false);
      expect(route.invalidates).toBe(false);
    }
    for (const path of [
      '/api/v1/bloem/admin/activity/live',
      '/api/v1/bloem/admin/activity/history',
      '/api/v1/bloem/admin/activity/accounts',
    ]) {
      expect(matchGatewayRoute('GET', path).noStore).toBe(true);
    }
  });

  it('never forwards the account-profile write from a browser', () => {
    expect(matchGatewayRoute('PUT', '/api/v1/bloem/account-profile').tier).toBe('native');
    expect(() => build('PUT', '/api/v1/bloem/account-profile')).toThrow(
      'Unsupported Velvet Server gateway request'
    );
  });
});
