// @vitest-environment node
import crypto from 'node:crypto';
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { applyGatewayTrust, gatewayTrustFromEnv } from '../../../client-address.js';
import { pkceS256, sha256b64url } from '../crypto.js';
import { velvetAccountDigest } from '../identity.js';
import { createSiloFacadeRouter } from '../router.js';
import { fakeClock, fakeStore } from './helpers/memoryStore.js';

// Contracts these tests pin (bloem-server internal/apiv2 and internal/auth; the apps' origin/main):
// - health: iOS ServerHealth / Android HealthResponse (every field optional).
// - identity: iOS ServerIdentity / Android ServerIdentity (server_id required).
// - providers: iOS AuthProviderCollection / Android AuthProviders (password_login, items[id,
//   display_name, mode, default; native_start_path optional]).
// - complete: iOS OAuthCompletion requires access_token, refresh_token, expires_in, next and a
//   LoggedInUser (id, username, email, role, permissions, download_allowed,
//   password_change_required); Android OAuthCompletion requires the three token fields.
// - refresh: iOS RefreshedTokens / Android RefreshResponse (access_token, refresh_token).
// - status: iOS/Android ServerStatus (started_at, restart_required, restart_requested).
// - app redirect: org.siloserver.silo:/auth/callback with code, state, server and iss (or error).

const PUBLIC_URL = 'https://velvet.example.test';
const PUBLIC_HOST = 'velvet.example.test';
const CALLBACK = `${PUBLIC_URL}/api/bloem/silo/oauth/callback`;
const SERVER_ID = '3f2a9d5e-6b1c-4c7e-9a0d-2f4b8c1e7a35';
const ISSUER = 'https://auth.example.test/application/o/velvet/';
const STARTED_AT = Date.UTC(2026, 10, 30, 8, 0, 0, 5);
const BINDER_COOKIE = 'bloem_silo_oauth_binder';
// The web sign-in's default scopes (oidc-session-settings.js).
const WEB_SCOPE = 'openid profile email groups';
// The test client connects from 127.0.0.1: listed, it is the trusted proxy.
const TRUSTED_PEER = Object.freeze({ VELVET_WEB_TRUSTED_PROXIES: '127.0.0.1' });
const ENV = Object.freeze({
  BLOEM_SILO_TOKEN_KEY: crypto.randomBytes(32).toString('base64'),
  BLOEM_SILO_POSTER_KEY: crypto.randomBytes(32).toString('base64'),
  BLOEM_SILO_SERVER_ID: SERVER_ID,
});

const ADMIN = Object.freeze({
  sub: 'ak-sub-1',
  name: 'Ada Admin',
  preferred_username: 'ada',
  email: 'ada@example.test',
  roles: ['admin'],
});

function fakeOidc() {
  const state = {
    userinfo: { ...ADMIN },
    codeTokens: { access_token: 'ak-access-1', refresh_token: 'ak-refresh-1', id_token: 'id' },
    refreshTokens: { access_token: 'ak-access-2', refresh_token: 'ak-refresh-2' },
    refreshError: null,
  };
  const calls = { authorize: [], codeGrant: [], refresh: [], userinfo: [] };
  const configuration = { serverMetadata: () => ({ issuer: ISSUER }) };
  let n = 0;
  return {
    state,
    calls,
    clientId: 'velvet',
    clientSecret: 'client-secret',
    authority: ISSUER,
    discovery: vi.fn(async () => configuration),
    buildAuthorizationUrl: vi.fn((config, parameters) => {
      calls.authorize.push(parameters);
      const url = new URL('https://auth.example.test/application/o/authorize/');
      for (const [name, value] of Object.entries({
        client_id: 'velvet',
        response_type: 'code',
        ...parameters,
      })) {
        url.searchParams.set(name, value);
      }
      return url;
    }),
    authorizationCodeGrant: vi.fn(async (config, currentUrl, checks) => {
      calls.codeGrant.push({ currentUrl: currentUrl.href, checks });
      if (currentUrl.searchParams.get('state') !== checks.expectedState) {
        throw new Error('state mismatch');
      }
      if (currentUrl.searchParams.get('error')) throw new Error('authorization error');
      return {
        ...state.codeTokens,
        claims: () => ({ iss: ISSUER, sub: state.userinfo.sub, nonce: checks.expectedNonce }),
      };
    }),
    refreshTokenGrant: vi.fn(async (config, refreshToken) => {
      calls.refresh.push(refreshToken);
      if (state.refreshError) throw state.refreshError;
      return { ...state.refreshTokens, claims: () => ({ iss: ISSUER, sub: state.userinfo.sub }) };
    }),
    fetchUserInfo: vi.fn(async (config, accessToken, expectedSubject) => {
      calls.userinfo.push({ accessToken, expectedSubject });
      return { ...state.userinfo };
    }),
    randomState: () => `state-${++n}`,
    randomNonce: () => `nonce-${++n}`,
  };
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

async function start({ trustEnv = TRUSTED_PEER, ...overrides } = {}) {
  const clock = fakeClock();
  const store = overrides.store ?? fakeStore(clock);
  const oidc = 'oidc' in overrides ? overrides.oidc : fakeOidc();
  const fetchImpl = vi.fn(async () => new Response(null, { status: 204 }));
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const limited = [];
  const app = express();
  // The gateway's own trust policy: forwarded proto and host count only from a trusted peer.
  applyGatewayTrust(app, gatewayTrustFromEnv(trustEnv));
  app.use(
    createSiloFacadeRouter({
      env: ENV,
      store,
      oidc,
      logger,
      rateLimiter: (req, res, next) => {
        limited.push(`${req.method} ${req.path}`);
        next();
      },
      publicUrl: PUBLIC_URL,
      version: '9.9.9',
      startedAt: STARTED_AT,
      coreBaseUrl: 'http://core.test',
      fetchImpl,
      sessionCookieName: 'velvet.sid',
      scope: WEB_SCOPE,
      now: clock.now,
      ...overrides,
    })
  );
  // Stands in for everything Velvet mounts after the façade.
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
          headers: {
            host: PUBLIC_HOST,
            'x-forwarded-proto': 'https',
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

  // Binder cookies by Authentik state, as the browser that started each flow holds them.
  const binders = new Map();
  return { request, clock, store, oidc, fetchImpl, logger, limited, binders };
}

const newVerifier = () => crypto.randomBytes(32).toString('base64url');
const newAppState = () => crypto.randomBytes(16).toString('base64url');

const startQuery = ({ challenge, method = 'S256', appState } = {}) => {
  const query = new URLSearchParams();
  if (challenge !== undefined) query.set('code_challenge', challenge);
  if (method !== null) query.set('code_challenge_method', method);
  if (appState !== undefined) query.set('app_state', appState);
  return `/api/v2/auth/oauth/1/native/start?${query}`;
};

/** Native start up to the Authentik redirect; returns the Authentik state and the app's values. */
async function beginSignIn(ctx) {
  const verifier = newVerifier();
  const appState = newAppState();
  const res = await ctx.request('GET', startQuery({ challenge: pkceS256(verifier), appState }));
  expect(res.status).toBe(302);
  const authorize = new URL(res.headers.location);
  const state = authorize.searchParams.get('state');
  const setCookie = [res.headers['set-cookie'] ?? []]
    .flat()
    .find((line) => line.startsWith(`${BINDER_COOKIE}=`));
  const binder = setCookie?.split(';')[0].slice(BINDER_COOKIE.length + 1);
  if (binder) ctx.binders.set(state, binder);
  return { verifier, appState, authorize, state, setCookie, binder };
}

/**
 * Authentik's redirect back to the façade, from the browser holding the flow's binder (or the
 * `cookie` value given; null sends none). Returns the response.
 */
async function callback(ctx, state, extra = {}, { cookie = ctx.binders.get(state) } = {}) {
  const query = new URLSearchParams({ code: 'ak-code', state, iss: ISSUER, ...extra });
  return ctx.request('GET', `/api/bloem/silo/oauth/callback?${query}`, {
    headers: cookie ? { cookie: `theme=dark; ${BINDER_COOKIE}=${cookie}` } : {},
  });
}

/** Whether a response clears the binder cookie. */
const clearsBinder = (res) =>
  [res.headers['set-cookie'] ?? []]
    .flat()
    .some(
      (line) =>
        line.startsWith(`${BINDER_COOKIE}=;`) &&
        /Path=\/api\/bloem\/silo\/oauth\/callback/.test(line) &&
        /Expires=Thu, 01 Jan 1970/.test(line)
    );

const appRedirect = (res) => {
  expect(res.status).toBe(302);
  const url = new URL(res.headers.location);
  expect(url.protocol).toBe('org.siloserver.silo:');
  expect(url.pathname).toBe('/auth/callback');
  return url.searchParams;
};

/** A whole sign-in: the token response body and the values used. */
async function signIn(ctx) {
  const begun = await beginSignIn(ctx);
  const params = appRedirect(await callback(ctx, begun.state));
  const res = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
    body: { code: params.get('code'), code_verifier: begun.verifier },
  });
  expect(res.status).toBe(200);
  return { ...begun, tokens: res.json };
}

const bearer = (token) => ({ authorization: `Bearer ${token}` });
const settle = () => new Promise((resolve) => setImmediate(resolve));

describe('Silo façade: discovery', () => {
  it('test_health_identity_providers_shapes', async () => {
    const ctx = await start();

    const health = await ctx.request('GET', '/api/v1/health');
    expect(health.status).toBe(200);
    expect(health.headers['content-type']).toMatch(/^application\/json/);
    expect(health.json).toEqual({ status: 'ok', server_name: 'Velvet', version: '9.9.9' });

    const identity = await ctx.request('GET', '/api/v2/system/identity');
    expect(identity.status).toBe(200);
    expect(identity.json).toEqual({ server_id: SERVER_ID, server_name: 'Velvet' });

    const providers = await ctx.request('GET', '/api/v2/auth/providers');
    expect(providers.status).toBe(200);
    expect(providers.json).toEqual({
      password_login: false,
      items: [
        {
          id: '1',
          display_name: 'Authentik',
          mode: 'oauth',
          default: true,
          native_start_path: '/api/v2/auth/oauth/1/native/start',
        },
      ],
    });

    expect(ctx.limited).toEqual([
      'GET /api/v1/health',
      'GET /api/v2/system/identity',
      'GET /api/v2/auth/providers',
    ]);
  });

  it('leaves /api/v1/health to Velvet for versioned, web-session and web SDK requests', async () => {
    const ctx = await start();
    for (const headers of [
      { 'velvet-api-version': 'v1' },
      { cookie: 'theme=dark; velvet.sid=s%3Aabc' },
      { 'velvet-device-class': 'desktop' },
    ]) {
      const res = await ctx.request('GET', '/api/v1/health', { headers });
      expect(res.status).toBe(299);
      expect(res.text).toBe('velvet');
    }
    // A cookie that is not the web session does not count.
    const other = await ctx.request('GET', '/api/v1/health', { headers: { cookie: 'theme=dark' } });
    expect(other.status).toBe(200);
    // Neither do other Velvet paths.
    expect((await ctx.request('GET', '/api/v1/system/info')).status).toBe(299);
    expect(ctx.limited).toEqual(['GET /api/v1/health']);
  });

  it('answers an unknown /api/v2 route with 404 JSON', async () => {
    const ctx = await start();
    const res = await ctx.request('GET', '/api/v2/admin/insights');
    expect(res.status).toBe(404);
    expect(res.json).toMatchObject({ error: 'not_found' });
  });
});

describe('Silo façade: native start', () => {
  it('test_native_start_rejects_bad_challenge_and_origin', async () => {
    const ctx = await start();
    const challenge = pkceS256(newVerifier());
    const appState = newAppState();
    const cases = [
      startQuery({ appState }),
      startQuery({ challenge: challenge.slice(0, 42), appState }),
      startQuery({ challenge: `${challenge.slice(0, 42)}=`, appState }),
      startQuery({ challenge, method: 'plain', appState }),
      startQuery({ challenge, method: null, appState }),
      startQuery({ challenge }),
      startQuery({ challenge, appState: 'has space' }),
      startQuery({ challenge, appState: 'x'.repeat(513) }),
      `${startQuery({ challenge, appState })}&app_state=second`,
    ];
    for (const path of cases) {
      const res = await ctx.request('GET', path);
      expect(res.status, path).toBe(400);
      expect(res.headers['content-type'], path).toMatch(/^text\/plain/);
      expect(res.headers.location, path).toBeUndefined();
    }

    // A valid start on another origin than the public URL.
    const valid = startQuery({ challenge, appState });
    for (const headers of [
      { host: 'evil.example.test' },
      { host: `${PUBLIC_HOST}:8443` },
      { 'x-forwarded-proto': 'http' },
    ]) {
      const res = await ctx.request('GET', valid, { headers });
      expect(res.status, JSON.stringify(headers)).toBe(400);
      expect(res.headers['content-type']).toMatch(/^text\/plain/);
      expect(res.headers.location).toBeUndefined();
    }

    expect(ctx.oidc.buildAuthorizationUrl).not.toHaveBeenCalled();
    expect([...ctx.store.data.keys()].filter((key) => key.includes(':flow:'))).toEqual([]);
  });

  it('test_native_start_redirects_to_authentik_with_facade_callback_and_offline_access', async () => {
    const ctx = await start();
    const res = await ctx.request(
      'GET',
      startQuery({ challenge: pkceS256(newVerifier()), appState: newAppState() })
    );
    expect(res.status).toBe(302);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.headers['referrer-policy']).toBe('no-referrer');
    const location = new URL(res.headers.location);
    expect(location.origin + location.pathname).toBe(
      'https://auth.example.test/application/o/authorize/'
    );
    expect(location.searchParams.get('redirect_uri')).toBe(CALLBACK);
    // The web's configured scopes (where Authentik releases the admin role) plus offline_access.
    expect(location.searchParams.get('scope')).toBe('openid profile email groups offline_access');
    expect(location.searchParams.get('state')).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(location.searchParams.get('nonce')).toBeTruthy();
    // PKCE on the Authentik leg too.
    expect(location.searchParams.get('code_challenge')).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(location.searchParams.get('code_challenge_method')).toBe('S256');
    expect([...ctx.store.data.keys()].filter((key) => key.includes(':flow:'))).toHaveLength(1);

    // The browser-binding cookie, scoped to the façade callback for the flow's life.
    const binderCookie = [res.headers['set-cookie']]
      .flat()
      .find((line) => line.startsWith(`${BINDER_COOKIE}=`));
    expect(binderCookie).toBeTruthy();
    const attributes = binderCookie.split(';').map((part) => part.trim());
    expect(attributes[0]).toMatch(new RegExp(`^${BINDER_COOKIE}=[A-Za-z0-9_-]{43}$`));
    expect(attributes).toEqual(
      expect.arrayContaining([
        'Max-Age=600',
        'Path=/api/bloem/silo/oauth/callback',
        'HttpOnly',
        'Secure',
        'SameSite=Lax',
      ])
    );
    // Only its hash is stored.
    const binder = attributes[0].slice(BINDER_COOKIE.length + 1);
    const raw = ctx.store
      .rawValues()
      .map(([key, value]) => key + value)
      .join('\n');
    expect(raw).not.toContain(binder);
    expect(raw).toContain(sha256b64url(binder));
  });

  it('requests exactly the web scopes plus offline_access, once each', async () => {
    const ctx = await start({ scope: 'openid  profile email groups offline_access openid' });
    const res = await ctx.request(
      'GET',
      startQuery({ challenge: pkceS256(newVerifier()), appState: newAppState() })
    );
    expect(new URL(res.headers.location).searchParams.get('scope')).toBe(
      'openid profile email groups offline_access'
    );
  });

  it('ignores forwarded headers from an untrusted peer in the origin check', async () => {
    // No trusted proxy: X-Forwarded-Proto and X-Forwarded-Host from the peer do not count.
    const ctx = await start({ trustEnv: {} });
    const path = startQuery({ challenge: pkceS256(newVerifier()), appState: newAppState() });
    for (const headers of [
      { 'x-forwarded-proto': 'https' },
      { host: 'evil.example.test', 'x-forwarded-host': PUBLIC_HOST, 'x-forwarded-proto': 'https' },
    ]) {
      const res = await ctx.request('GET', path, { headers });
      expect(res.status).toBe(400);
      expect(res.headers['content-type']).toMatch(/^text\/plain/);
      expect(res.headers.location).toBeUndefined();
    }
    // From the trusted proxy, its forwarded host and proto name the origin.
    const trusted = await start();
    const ok = await trusted.request('GET', path, {
      headers: { host: '10.0.0.5:3000', 'x-forwarded-host': PUBLIC_HOST },
    });
    expect(ok.status).toBe(302);
  });

  it('reuses Authentik discovery, and looks again after a failure', async () => {
    const ctx = await start();
    await signIn(ctx).then(({ tokens }) =>
      ctx.request('POST', '/api/v2/auth/refresh', { body: { refresh_token: tokens.refresh_token } })
    );
    expect(ctx.oidc.discovery).toHaveBeenCalledTimes(1);

    const failing = await start();
    failing.oidc.discovery.mockRejectedValueOnce(new Error('unreachable'));
    const path = () => startQuery({ challenge: pkceS256(newVerifier()), appState: newAppState() });
    // Silo's reason for an identity provider that cannot be reached; logged at error.
    expect(appRedirect(await failing.request('GET', path())).get('error')).toBe(
      'provider_unavailable'
    );
    expect(failing.logger.error).toHaveBeenCalled();
    const retried = await failing.request('GET', path());
    expect(new URL(retried.headers.location).origin).toBe('https://auth.example.test');
    expect(failing.oidc.discovery).toHaveBeenCalledTimes(2);
  });
});

describe('Silo façade: Authentik callback', () => {
  it('test_callback_admin_redirects_to_app_with_code_state_server_iss', async () => {
    const ctx = await start();
    const begun = await beginSignIn(ctx);
    const res = await callback(ctx, begun.state);
    expect(res.headers['cache-control']).toBe('no-store');
    const params = appRedirect(res);
    expect([...params.keys()].sort()).toEqual(['code', 'iss', 'server', 'state']);
    expect(params.get('code')).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(params.get('state')).toBe(begun.appState);
    expect(params.get('server')).toBe(SERVER_ID);
    expect(params.get('iss')).toBe(PUBLIC_URL);

    const grant = ctx.oidc.calls.codeGrant[0];
    expect(grant.currentUrl.startsWith(`${CALLBACK}?`)).toBe(true);
    expect(grant.checks).toMatchObject({
      expectedState: begun.state,
      expectedNonce: begun.authorize.searchParams.get('nonce'),
    });
    // The grant gets the verifier of the authorize request's PKCE challenge.
    expect(pkceS256(grant.checks.pkceCodeVerifier)).toBe(
      begun.authorize.searchParams.get('code_challenge')
    );
    // The binder serves this one callback.
    expect(clearsBinder(res)).toBe(true);
    expect(ctx.oidc.calls.userinfo).toEqual([
      { accessToken: 'ak-access-1', expectedSubject: 'ak-sub-1' },
    ]);

    // The flow is single use: Authentik's redirect replayed is a plain-text 400.
    const replay = await callback(ctx, begun.state);
    expect(replay.status).toBe(400);
    expect(replay.headers['content-type']).toMatch(/^text\/plain/);
    expect(replay.headers.location).toBeUndefined();
    // So is an unknown state.
    expect((await callback(ctx, 'x'.repeat(43))).status).toBe(400);
  });

  it('test_callback_without_binder_cookie_gets_no_redirect', async () => {
    const ctx = await start();
    const begun = await beginSignIn(ctx);
    const res = await callback(ctx, begun.state, {}, { cookie: null });
    expect(res.status).toBe(400);
    expect(res.headers['content-type']).toMatch(/^text\/plain/);
    expect(res.headers.location).toBeUndefined();
    expect(res.text).not.toContain(begun.appState);
    expect(clearsBinder(res)).toBe(true);
    // Nothing reached Authentik, and no completion code exists.
    expect(ctx.oidc.authorizationCodeGrant).not.toHaveBeenCalled();
    expect([...ctx.store.data.keys()].filter((key) => key.includes(':code:'))).toEqual([]);
    // The flow is spent: the right browser cannot use it afterwards either.
    expect((await callback(ctx, begun.state)).status).toBe(400);

    // Authentik's error answer is no exception: still no redirect without the binder.
    const declined = await beginSignIn(ctx);
    const declinedRes = await callback(
      ctx,
      declined.state,
      { error: 'access_denied' },
      {
        cookie: null,
      }
    );
    expect(declinedRes.status).toBe(400);
    expect(declinedRes.headers.location).toBeUndefined();
  });

  it('test_callback_with_wrong_binder_400', async () => {
    const ctx = await start();
    // The attacker's start and the victim's browser: each holds only its own binder.
    const attacker = await beginSignIn(ctx);
    const victim = await beginSignIn(ctx);
    const res = await callback(ctx, attacker.state, {}, { cookie: victim.binder });
    expect(res.status).toBe(400);
    expect(res.headers['content-type']).toMatch(/^text\/plain/);
    expect(res.headers.location).toBeUndefined();
    expect(clearsBinder(res)).toBe(true);
    expect(ctx.oidc.authorizationCodeGrant).not.toHaveBeenCalled();
    // A forged value of the right shape fails too.
    const other = await beginSignIn(ctx);
    const forged = await callback(ctx, other.state, {}, { cookie: 'A'.repeat(43) });
    expect(forged.status).toBe(400);
    expect(forged.headers.location).toBeUndefined();
    // The victim's own flow still works in the victim's browser.
    expect(appRedirect(await callback(ctx, victim.state)).get('code')).toMatch(
      /^[A-Za-z0-9_-]{43}$/
    );
  });

  it('test_callback_non_admin_redirects_with_not_permitted', async () => {
    const ctx = await start();
    ctx.oidc.state.userinfo = { ...ADMIN, roles: ['viewer'] };
    const begun = await beginSignIn(ctx);
    const params = appRedirect(await callback(ctx, begun.state));
    expect(Object.fromEntries(params)).toEqual({
      error: 'not_permitted',
      state: begun.appState,
      server: SERVER_ID,
      iss: PUBLIC_URL,
    });
    expect([...ctx.store.data.keys()].filter((key) => key.includes(':code:'))).toEqual([]);

    // Authentik's own refusal (its policy, or the person declined) reaches the app as not_permitted
    // too: Silo's reason, which both apps word as "isn't allowed to sign in to this server".
    const declined = await beginSignIn(ctx);
    const declinedParams = appRedirect(
      await callback(ctx, declined.state, { error: 'access_denied' })
    );
    expect(declinedParams.get('error')).toBe('not_permitted');
    expect(declinedParams.get('state')).toBe(declined.appState);
  });

  it('test_callback_without_authentik_refresh_token_is_login_failed', async () => {
    const ctx = await start();
    ctx.oidc.state.codeTokens = { access_token: 'ak-access-1', id_token: 'id' };
    const begun = await beginSignIn(ctx);
    const params = appRedirect(await callback(ctx, begun.state));
    expect(params.get('error')).toBe('login_failed');
    expect(params.get('state')).toBe(begun.appState);
    expect(params.get('iss')).toBe(PUBLIC_URL);
    expect(params.has('code')).toBe(false);

    // A failed code exchange is login_failed as well.
    ctx.oidc.state.codeTokens = { access_token: 'ak-access-1', refresh_token: 'ak-refresh-1' };
    ctx.oidc.authorizationCodeGrant.mockRejectedValueOnce(new Error('invalid_grant'));
    const again = await beginSignIn(ctx);
    expect(appRedirect(await callback(ctx, again.state)).get('error')).toBe('login_failed');
  });
});

describe('Silo façade: completion, refresh, logout', () => {
  it('test_complete_issues_tokens_and_pushes_profile', async () => {
    const ctx = await start();
    const begun = await beginSignIn(ctx);
    const params = appRedirect(await callback(ctx, begun.state));
    const res = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
      body: { code: params.get('code'), code_verifier: begun.verifier },
    });
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.json).toEqual({
      access_token: expect.stringMatching(/^[A-Za-z0-9_-]{43}$/),
      refresh_token: expect.stringMatching(/^[A-Za-z0-9_-]{43}$/),
      expires_in: 3600,
      token_type: 'Bearer',
      next: '/',
      user: {
        id: velvetAccountDigest(ISSUER, 'ak-sub-1'),
        username: 'ada',
        display_name: 'Ada Admin',
        is_admin: true,
        email: 'ada@example.test',
        role: 'admin',
        permissions: [],
        download_allowed: false,
        password_change_required: false,
      },
    });

    // Phase 3's pushAccountProfile, as the user, with the Authentik access token.
    await settle();
    expect(ctx.fetchImpl).toHaveBeenCalledTimes(1);
    const [url, init] = ctx.fetchImpl.mock.calls[0];
    expect(url).toBe('http://core.test/api/v1/bloem/account-profile');
    expect(init.method).toBe('PUT');
    expect(init.headers.Authorization).toBe('Bearer ak-access-1');
    expect(JSON.parse(init.body)).toEqual({
      displayName: 'Ada Admin',
      email: 'ada@example.test',
      preferredUsername: 'ada',
    });

    const status = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(res.json.access_token),
    });
    expect(status.status).toBe(200);
  });

  it('test_complete_wrong_verifier_or_reuse_400', async () => {
    const ctx = await start();

    const first = await beginSignIn(ctx);
    const firstCode = appRedirect(await callback(ctx, first.state)).get('code');
    const wrong = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
      body: { code: firstCode, code_verifier: newVerifier() },
    });
    expect(wrong.status).toBe(400);
    expect(wrong.json).toEqual({ error: 'invalid_grant' });
    // A wrong verifier burns the code.
    const after = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
      body: { code: firstCode, code_verifier: first.verifier },
    });
    expect(after.status).toBe(400);
    expect(after.json).toEqual({ error: 'invalid_grant' });

    const second = await beginSignIn(ctx);
    const secondCode = appRedirect(await callback(ctx, second.state)).get('code');
    const body = { code: secondCode, code_verifier: second.verifier };
    expect((await ctx.request('POST', '/api/v2/auth/oauth/complete', { body })).status).toBe(200);
    const reuse = await ctx.request('POST', '/api/v2/auth/oauth/complete', { body });
    expect(reuse.status).toBe(400);
    expect(reuse.json).toEqual({ error: 'invalid_grant' });

    // An expired code.
    const third = await beginSignIn(ctx);
    const thirdCode = appRedirect(await callback(ctx, third.state)).get('code');
    ctx.clock.advance(61);
    const expired = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
      body: { code: thirdCode, code_verifier: third.verifier },
    });
    expect(expired.status).toBe(400);

    // Malformed requests.
    for (const bad of [{}, { code: secondCode }, { code: 7, code_verifier: second.verifier }]) {
      const res = await ctx.request('POST', '/api/v2/auth/oauth/complete', { body: bad });
      expect(res.status).toBe(400);
      expect(res.json).toEqual({ error: 'invalid_request' });
    }
    const notJson = await ctx.request('POST', '/api/v2/auth/oauth/complete', { body: '{nope' });
    expect(notJson.status).toBe(400);
    expect(notJson.json).toEqual({ error: 'invalid_request' });
  });

  it('test_refresh_rotates_and_rechecks_authentik_admin', async () => {
    const ctx = await start();
    const { tokens } = await signIn(ctx);
    ctx.oidc.state.userinfo = { ...ADMIN, name: 'Ada Lovelace' };

    const res = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    expect(res.json).toMatchObject({
      expires_in: 3600,
      token_type: 'Bearer',
      user: {
        id: velvetAccountDigest(ISSUER, 'ak-sub-1'),
        display_name: 'Ada Lovelace',
        is_admin: true,
      },
    });
    expect(res.json.access_token).not.toBe(tokens.access_token);
    expect(res.json.refresh_token).not.toBe(tokens.refresh_token);
    // Re-checked with Authentik: refresh grant, then UserInfo for the same subject.
    expect(ctx.oidc.calls.refresh).toEqual(['ak-refresh-1']);
    expect(ctx.oidc.calls.userinfo.at(-1)).toEqual({
      accessToken: 'ak-access-2',
      expectedSubject: 'ak-sub-1',
    });

    // Authentik's rotated refresh token is the one the next re-check uses.
    ctx.oidc.state.refreshTokens = { access_token: 'ak-access-3', refresh_token: 'ak-refresh-3' };
    const next = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: res.json.refresh_token },
    });
    expect(next.status).toBe(200);
    expect(ctx.oidc.calls.refresh).toEqual(['ak-refresh-1', 'ak-refresh-2']);

    // The old refresh token is single use.
    const old = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(old.status).toBe(401);
    const missing = await ctx.request('POST', '/api/v2/auth/refresh', { body: {} });
    expect(missing.status).toBe(400);
    expect(missing.json).toEqual({ error: 'invalid_request' });
  });

  it('test_refresh_rechecks_authentik_admin', async () => {
    const ctx = await start();

    // Removed from Velvet Admins: the refresh grant still works, UserInfo has no admin role.
    const removed = await signIn(ctx);
    ctx.oidc.state.userinfo = { ...ADMIN, roles: [] };
    const res = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: removed.tokens.refresh_token },
    });
    expect(res.status).toBe(401);
    expect(res.json).toEqual({ error: 'session_expired' });
    // The whole family is gone: the access token issued at sign-in stops working.
    const status = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(removed.tokens.access_token),
    });
    expect(status.status).toBe(401);

    // Authentik refuses the refresh token (user deleted or session revoked).
    ctx.oidc.state.userinfo = { ...ADMIN };
    const refused = await signIn(ctx);
    ctx.oidc.state.refreshError = Object.assign(new Error('invalid_grant'), {
      error: 'invalid_grant',
    });
    const refusedRes = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: refused.tokens.refresh_token },
    });
    expect(refusedRes.status).toBe(401);
    expect(
      (
        await ctx.request('GET', '/api/v2/admin/server/status', {
          headers: bearer(refused.tokens.access_token),
        })
      ).status
    ).toBe(401);

    // UserInfo for another subject.
    ctx.oidc.state.refreshError = null;
    const other = await signIn(ctx);
    ctx.oidc.state.userinfo = { ...ADMIN, sub: 'someone-else' };
    const otherRes = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: other.tokens.refresh_token },
    });
    expect(otherRes.status).toBe(401);
    expect(
      (
        await ctx.request('GET', '/api/v2/admin/server/status', {
          headers: bearer(other.tokens.access_token),
        })
      ).status
    ).toBe(401);
  });

  it('logs a failed revoke after a failed re-check at error level, without secrets', async () => {
    const clock = fakeClock();
    const working = fakeStore(clock);
    const store = { ...working, set: vi.fn(working.set) };
    const ctx = await start({ store, now: clock.now });
    const { tokens } = await signIn(ctx);
    ctx.oidc.state.userinfo = { ...ADMIN, roles: [] };
    store.set.mockResolvedValue(false);
    const res = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(res.status).toBe(401);
    expect(ctx.logger.error).toHaveBeenCalledWith(expect.stringContaining('could not be revoked'), {
      reason: 'write_failed',
    });
    const logged = JSON.stringify([ctx.logger.error.mock.calls, ctx.logger.warn.mock.calls]);
    for (const secret of [
      tokens.refresh_token,
      tokens.access_token,
      'ak-refresh-1',
      'ak-access-2',
    ]) {
      expect(logged).not.toContain(secret);
    }
  });

  it('test_logout_revokes', async () => {
    const ctx = await start();
    const { tokens } = await signIn(ctx);

    expect((await ctx.request('POST', '/api/v2/auth/logout')).status).toBe(401);

    const res = await ctx.request('POST', '/api/v2/auth/logout', {
      headers: bearer(tokens.access_token),
    });
    expect(res.status).toBe(204);
    const status = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(tokens.access_token),
    });
    expect(status.status).toBe(401);
    const refresh = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(refresh.status).toBe(401);
    // Logging out again with the dead token is 401.
    expect(
      (await ctx.request('POST', '/api/v2/auth/logout', { headers: bearer(tokens.access_token) }))
        .status
    ).toBe(401);
  });

  it('maps a failing token store to 503, never a token', async () => {
    const clock = fakeClock();
    const working = fakeStore(clock);
    const store = { ...working, set: vi.fn(working.set) };
    const ctx = await start({ store, now: clock.now });
    const begun = await beginSignIn(ctx);
    const code = appRedirect(await callback(ctx, begun.state)).get('code');
    store.set.mockResolvedValue(false);
    const res = await ctx.request('POST', '/api/v2/auth/oauth/complete', {
      body: { code, code_verifier: begun.verifier },
    });
    expect(res.status).toBe(503);
    expect(res.json).toEqual({ error: 'service_unavailable' });

    // A start whose flow cannot be stored goes back to the app as login_failed.
    const appState = newAppState();
    const start503 = await ctx.request(
      'GET',
      startQuery({ challenge: pkceS256(newVerifier()), appState })
    );
    const params = appRedirect(start503);
    expect(params.get('error')).toBe('login_failed');
    expect(params.get('state')).toBe(appState);
  });
});

describe('Silo façade: admin status', () => {
  it('test_status_requires_facade_token', async () => {
    const ctx = await start();
    const { tokens } = await signIn(ctx);

    for (const headers of [
      {},
      bearer(`gateway-${crypto.randomBytes(24).toString('hex')}`),
      bearer(crypto.randomBytes(32).toString('base64url')),
      { cookie: 'velvet.sid=s%3Abrowser-session' },
      { authorization: `Basic ${Buffer.from('a:b').toString('base64')}` },
      { authorization: `Bearer ${tokens.refresh_token}` },
    ]) {
      const res = await ctx.request('GET', '/api/v2/admin/server/status', { headers });
      expect(res.status).toBe(401);
      expect(res.json).toEqual({ error: 'unauthenticated' });
    }

    const ok = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(tokens.access_token),
    });
    expect(ok.status).toBe(200);
    expect(ok.json).toEqual({
      started_at: '2026-11-30T08:00:00.005Z',
      restart_required: false,
      restart_requested: false,
      version: '9.9.9',
    });

    ctx.clock.advance(3601);
    const expired = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(tokens.access_token),
    });
    expect(expired.status).toBe(401);
  });

  it('a Valkey outage is 503 (the app retries), not a sign-out, and is logged at error', async () => {
    const ctx = await start();
    const { tokens } = await signIn(ctx);
    ctx.store.down = true;
    const status = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(tokens.access_token),
    });
    expect(status.status).toBe(503);
    expect(status.json).toEqual({ error: 'service_unavailable' });
    const refreshed = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(refreshed.status).toBe(503);
    expect(ctx.logger.error).toHaveBeenCalled();
    ctx.store.down = false;
    // Valkey back: the same access and refresh tokens still work.
    const again = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: bearer(tokens.access_token),
    });
    expect(again.status).toBe(200);
    const rotated = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: tokens.refresh_token },
    });
    expect(rotated.status).toBe(200);
  });
});

describe('Silo façade: identity and feature switch', () => {
  it('test_identity_digest_matches_core', () => {
    // apps/server/internal/devicecredential/service_test.go
    // TestOwnerAccountIDIsThePrincipalIdentityDigest: OwnerAccountID is
    // storage.SubjectDigest("oidc_user\x00" + issuer + "\x00" + subject), the same as
    // httpapi.PrincipalIdentityDigest for an OIDC user.
    expect(velvetAccountDigest('https://issuer.example', 'alice')).toBe(
      '775a0599ba23bc9d72986cc09e8ab0191fd523497d32128d69fe258e5645a147'
    );
    expect(velvetAccountDigest(ISSUER, 'ak-sub-1')).toBe(
      crypto.createHash('sha256').update(`oidc_user\0${ISSUER}\0ak-sub-1`, 'utf8').digest('hex')
    );
    expect(() => velvetAccountDigest('', 'alice')).toThrow();
    expect(() => velvetAccountDigest(ISSUER, '')).toThrow();
  });

  it('test_facade_off_without_env', async () => {
    const variants = [
      { env: { ...ENV, BLOEM_SILO_TOKEN_KEY: undefined } },
      { env: { ...ENV, BLOEM_SILO_POSTER_KEY: undefined } },
      { env: { ...ENV, BLOEM_SILO_SERVER_ID: undefined } },
      { env: { ...ENV, BLOEM_SILO_POSTER_KEY: 'c2hvcnQ=' } },
      { env: { ...ENV, BLOEM_SILO_SERVER_ID: 'not-a-uuid' } },
      { oidc: null },
      { publicUrl: '' },
    ];
    for (const variant of variants) {
      const ctx = await start(variant);
      for (const path of [
        '/api/v2/system/identity',
        '/api/v2/auth/providers',
        '/api/v2/admin/server/status',
        '/api/bloem/silo/oauth/callback?state=x',
      ]) {
        const res = await ctx.request('GET', path);
        expect(res.status, path).toBe(404);
        expect(res.json, path).toMatchObject({ error: 'not_found' });
      }
      expect((await ctx.request('POST', '/api/v2/auth/oauth/complete', { body: {} })).status).toBe(
        404
      );
      // Velvet keeps /api/v1/health.
      expect((await ctx.request('GET', '/api/v1/health')).status).toBe(299);
      // One startup notice, naming no value.
      expect(ctx.logger.notice).toHaveBeenCalledTimes(1);
      const logged = JSON.stringify(ctx.logger.notice.mock.calls);
      expect(logged).not.toContain(ENV.BLOEM_SILO_TOKEN_KEY);
      expect(logged).not.toContain(ENV.BLOEM_SILO_POSTER_KEY);
    }
  });
});
