// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';
import express from 'express';
import session from 'express-session';
import { createVelvetServerGateway } from '../velvet-server-gateway.js';
import { createOidcSessionAccessTokenRefresher } from '../oidc-session-refresh.js';

async function renewal(error) {
  const request = {
    method: 'GET',
    originalUrl: '/api/v1/libraries',
    headers: {},
    sessionID: 'fixture',
    session: {
      user: { id: 'viewer' },
      tokens: { access_token: 'expired-fixture', refresh_token: 'refresh-fixture' },
      save: (done) => done(),
    },
    once() {},
    off() {},
  };
  const expireSession = vi.fn();
  const headers = new Map();
  const response = {
    status: vi.fn().mockReturnThis(),
    send: vi.fn().mockReturnThis(),
    setHeader: (key, value) => headers.set(key, value),
    once() {},
    off() {},
  };
  await createVelvetServerGateway({
    origin: 'http://server.invalid',
    fetchImpl: async () =>
      Response.json({ error: { code: 'authentication_required' } }, { status: 401 }),
    refreshSessionAccessToken: createOidcSessionAccessTokenRefresher({
      getOidcClient: () => ({
        authority: 'https://identity.invalid',
        clientId: 'fixture',
        clientSecret: 'fixture',
        discovery: async () => ({}),
        refreshTokenGrant: async () => {
          throw error;
        },
      }),
    }),
    expireSession,
    logger: { warn() {} },
  })(request, response);
  return { response, headers, expireSession };
}

describe('renewal failures at the authenticated gateway', () => {
  it('keeps the session when the identity provider temporarily cannot be reached', async () => {
    const { response, headers, expireSession } = await renewal(new TypeError('fetch failed'));
    expect(response.status).toHaveBeenCalledWith(503);
    expect(headers.has('X-Velvet-Session-Expired')).toBe(false);
    expect(expireSession).not.toHaveBeenCalled();
  });

  it('keeps the session when provider client configuration needs repair', async () => {
    const error = Object.assign(new Error('OAuth response error'), { error: 'invalid_client' });
    const { response, headers, expireSession } = await renewal(error);
    expect(response.status).toHaveBeenCalledWith(503);
    expect(headers.get('Retry-After')).toBe('5');
    expect(headers.has('X-Velvet-Session-Expired')).toBe(false);
    expect(expireSession).not.toHaveBeenCalled();
  });

  it('ends the local session when the provider definitively rejects its refresh grant', async () => {
    const error = Object.assign(new Error('OAuth response error'), { error: 'invalid_grant' });
    const { response, headers, expireSession } = await renewal(error);
    expect(response.status).toHaveBeenCalledWith(401);
    expect(headers.get('X-Velvet-Session-Expired')).toBe('true');
    expect(expireSession).toHaveBeenCalledOnce();
  });

  it('adopts persisted renewal when another request receives its expired-token response later', async () => {
    let releaseSecond;
    let bothStarted;
    const secondResponse = new Promise((resolve) => {
      releaseSecond = resolve;
    });
    const bothRequests = new Promise((resolve) => {
      bothStarted = resolve;
    });
    let oldRequests = 0;
    let grants = 0;
    const app = express();
    app.use(
      session({ secret: 'synthetic-test-session-secret', resave: false, saveUninitialized: false })
    );
    app.get('/fixture-login', (req, res) => {
      req.session.user = { id: 'viewer' };
      req.session.tokens = { access_token: 'old-access', refresh_token: 'old-refresh' };
      res.json({ ok: true });
    });
    app.get('/fixture-session', (req, res) => res.json({ signedIn: Boolean(req.session.user) }));
    app.use(
      '/api/v1',
      createVelvetServerGateway({
        origin: 'http://server.invalid',
        fetchImpl: async (request) => {
          if (request.headers.get('authorization') === 'Bearer new-access')
            return Response.json({ items: [] });
          oldRequests++;
          if (oldRequests === 2) {
            bothStarted();
            await secondResponse;
          }
          return Response.json({ error: { code: 'authentication_required' } }, { status: 401 });
        },
        refreshSessionAccessToken: createOidcSessionAccessTokenRefresher({
          getOidcClient: () => ({
            authority: 'https://identity.invalid',
            clientId: 'fixture',
            clientSecret: 'fixture',
            discovery: async () => ({}),
            refreshTokenGrant: async (_config, credential) => {
              grants++;
              await bothRequests;
              if (grants > 1 || credential !== 'old-refresh') {
                throw Object.assign(new Error('Refresh token already rotated'), {
                  error: 'invalid_grant',
                });
              }
              return { access_token: 'new-access', refresh_token: 'new-refresh' };
            },
          }),
        }),
        expireSession: (req) =>
          new Promise((resolve, reject) =>
            req.session.destroy((error) => (error ? reject(error) : resolve()))
          ),
        logger: { warn() {} },
      })
    );
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));
    try {
      const base = `http://127.0.0.1:${server.address().port}`;
      const login = await fetch(`${base}/fixture-login`);
      const cookie = login.headers.get('set-cookie').split(';')[0];
      await login.arrayBuffer();
      const first = fetch(`${base}/api/v1/libraries`, { headers: { cookie } });
      const second = fetch(`${base}/api/v1/libraries`, { headers: { cookie } });
      const firstResult = await first;
      await firstResult.arrayBuffer();
      releaseSecond();
      const secondResult = await second;
      await secondResult.arrayBuffer();
      expect(firstResult.status).toBe(200);
      expect(secondResult.status).toBe(200);
      expect(grants).toBe(1);
      const current = await fetch(`${base}/fixture-session`, { headers: { cookie } });
      expect(await current.json()).toEqual({ signedIn: true });
    } finally {
      releaseSecond();
      bothStarted();
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    }
  });
});
