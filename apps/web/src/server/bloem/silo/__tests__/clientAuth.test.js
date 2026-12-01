// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { applyGatewayTrust, gatewayTrustFromEnv } from '../../../client-address.js';
import {
  DeviceCredentialUnusableError,
  DeviceCredentialsThrottledError,
  DeviceCredentialsUnavailableError,
} from '../../../core-device-credentials.js';
import { velvetAccountDigest } from '../identity.js';
import { createSiloFacadeRouter } from '../router.js';
import { createSiloTokenStore } from '../tokenStore.js';
import { ENV, ISSUER, PUBLIC_URL, fakeOidc } from './helpers/facade.js';
import { fakeClock, fakeStore } from './helpers/memoryStore.js';

// Contracts these tests pin (docs/bloem/silo-client-api-survey.md, the apps' decoders):
// - Apple (iosApp/Networking/APIv2): APIv2SystemInfo, APIv2SetupStatus, APIv2LoginTokens + APIv2Account,
//   APIv2Profile (23 members), APIv2UserLibrary, APIv2DeviceStart, APIv2DevicePoll.validated(),
//   APIv2DeviceCapability; problem documents need type, title, status, detail.
// - Android (shared/.../network): SystemInfo, TokenPairV2 + AuthUserV2 (id a JSON string), DevicePollV2,
//   DeviceCapabilityV2, UserLibrariesV2 (positive decimal ids, no has_more), HealthStatus, ProfileV2.
// - Roku: integer api_major 2, providers.password_login, device capability state.

const SERVER_ID = ENV.BLOEM_SILO_SERVER_ID;
const CORE = 'http://core.test';
const ADA_DIGEST = 'a'.repeat(64);
const ADA = Object.freeze({ username: 'velvet-ada123', code: 'abcd-efgh-jkmn' });
const SESSION_USER = Object.freeze({
  id: 'ak-sub-ada',
  issuer: ISSUER,
  email: 'ada@example.test',
  name: 'Ada Lovelace',
  profile: { preferred_username: 'ada', email: 'ada@example.test' },
});
const SESSION_DIGEST = velvetAccountDigest(ISSUER, SESSION_USER.id);
const MOVIE_LIBRARY = '11111111-1111-4111-8111-111111111111';
const SCENE_LIBRARY = '22222222-2222-4222-8222-222222222222';
const VR_LIBRARY = '33333333-3333-4333-8333-333333333333';
// Never in a log line.
const SECRETS = [ADA.code, 'abcd-efgh-wxyz', 'browser-access-1', 'ada@example.test', '203.0.113.9'];
const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;

const jsonType = (value) =>
  value === null
    ? 'null'
    : Array.isArray(value)
      ? 'array'
      : Number.isInteger(value)
        ? 'integer'
        : typeof value;

/** Every member present with its JSON type ('date' = RFC 3339 UTC with milliseconds). */
function expectShape(object, spec) {
  expect(jsonType(object)).toBe('object');
  for (const [key, type] of Object.entries(spec)) {
    expect(object, `member ${key}`).toHaveProperty(key);
    if (type === 'date') {
      expect(object[key], key).toMatch(INSTANT);
    } else {
      expect(jsonType(object[key]), key).toBe(type);
    }
  }
}

const ACCOUNT = {
  id: 'string',
  username: 'string',
  email: 'string',
  role: 'string',
  permissions: 'array',
  download_allowed: 'boolean',
};
const TOKEN_PAIR = {
  access_token: 'string',
  refresh_token: 'string',
  expires_in: 'integer',
  user: 'object',
};
const PROFILE = {
  id: 'string',
  name: 'string',
  avatar: 'string',
  avatar_source: 'string',
  has_pin: 'boolean',
  is_child: 'boolean',
  is_primary: 'boolean',
  max_content_rating: 'string',
  quality_preference: 'string',
  language: 'string',
  preferred_metadata_language: 'string',
  subtitle_language: 'string',
  subtitle_mode: 'string',
  auto_skip_intro: 'boolean',
  auto_skip_credits: 'boolean',
  auto_skip_recap: 'boolean',
  auto_play_next_preview: 'boolean',
  show_forced_subtitles: 'boolean',
  library_restrictions_enabled: 'boolean',
  allowed_library_ids: 'array',
  max_playback_quality: 'string',
  created_at: 'date',
  updated_at: 'date',
};
const PROBLEM = { type: 'string', title: 'string', status: 'integer', detail: 'string' };

function expectProblem(res, status, code) {
  expect(res.status).toBe(status);
  expect(res.headers['content-type']).toMatch(/^application\/problem\+json/);
  expectShape(res.json, PROBLEM);
  expect(res.json.status).toBe(status);
  if (code) expect(res.json.type.split('/').at(-1)).toBe(code);
}

/** Core's app-password check over a table of valid credentials, with switchable failures. */
function fakeDeviceCredentials() {
  const state = {
    valid: new Map([[`${ADA.username}:${ADA.code}`, ADA_DIGEST]]),
    // null | 'throttled' | 'unavailable' | 'unusable'
    failure: null,
    calls: [],
  };
  return {
    state,
    isAvailable: () => true,
    validateUsernameCode: vi.fn(async (username, code, options) => {
      state.calls.push({ username, code, options });
      if (state.failure === 'throttled') throw new DeviceCredentialsThrottledError(42);
      if (state.failure === 'unavailable') throw new DeviceCredentialsUnavailableError();
      if (state.failure === 'unusable') throw new DeviceCredentialUnusableError();
      const accountId = state.valid.get(`${username}:${code}`);
      return accountId ? { accountId, userId: accountId.slice(0, 32), tokenId: 'cred-1' } : null;
    }),
  };
}

/** Core as the app user (userCore.js): the libraries list, two pages. */
function fakeUserCore() {
  const state = { calls: [], libraries: [] };
  state.libraries = [
    { id: MOVIE_LIBRARY, name: 'Hardcore', createdAt: '2026-01-01T00:00:00Z' },
    { id: SCENE_LIBRARY, name: 'Scenes', createdAt: '2026-01-02T00:00:00Z' },
    { id: VR_LIBRARY, name: 'VR', createdAt: '2026-01-03T00:00:00Z' },
  ];
  return {
    state,
    forCredential: (credential, options) => ({
      send: vi.fn(async (method, path, { query } = {}) => {
        state.calls.push({ credential, options, method, path, query });
        if (state.failure === 'unavailable') {
          const { CoreUnavailableError } = await import('../core.js');
          throw new CoreUnavailableError(`${method} ${path}`, { status: 502 });
        }
        if (path !== '/api/v1/libraries') throw new Error(`unexpected ${path}`);
        if (!query?.cursor) return { items: state.libraries.slice(0, 2), nextCursor: 'page-2' };
        return { items: state.libraries.slice(2), nextCursor: null };
      }),
    }),
  };
}

/** Core's device-credential creation as the browser user (POST /api/v1/account/device-credentials). */
function fakeCoreFetch() {
  const state = { calls: [], failure: null, made: 0 };
  const fetchImpl = vi.fn(async (url, init = {}) => {
    const target = new URL(String(url));
    state.calls.push({
      path: target.pathname,
      method: init.method,
      authorization: init.headers?.Authorization,
      body: init.body ? JSON.parse(init.body) : undefined,
    });
    if (target.pathname !== '/api/v1/account/device-credentials' || init.method !== 'POST') {
      return Response.json({ error: { code: 'not_found' } }, { status: 404 });
    }
    if (init.headers?.Authorization === 'Bearer browser-access-expired') {
      return Response.json({ error: { code: 'unauthenticated' } }, { status: 401 });
    }
    if (state.failure === 'limit') {
      return Response.json({ error: { code: 'device_credential_limit' } }, { status: 409 });
    }
    if (state.failure === 'down') throw new TypeError('fetch failed');
    state.made += 1;
    return Response.json(
      {
        credential: { id: `cred-${state.made}`, deviceName: 'x', purpose: 'general' },
        username: 'velvet-sess01',
        code: 'abcd-efgh-wxyz',
      },
      { status: 201 }
    );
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

async function start({ session = null, ...overrides } = {}) {
  const clock = fakeClock();
  const store = fakeStore(clock);
  let counter = 0;
  store.incr = async () => {
    counter += 1;
    return counter;
  };
  const deviceCredentials = fakeDeviceCredentials();
  const userCore = fakeUserCore();
  const core = fakeCoreFetch();
  const logger = { notice: vi.fn(), warn: vi.fn(), error: vi.fn(), info: vi.fn() };
  const browser = { session };
  const refreshSessionAccessToken = vi.fn(async (req) => {
    req.session.tokens.access_token = 'browser-access-2';
    return 'browser-access-2';
  });
  const app = express();
  applyGatewayTrust(app, gatewayTrustFromEnv({ VELVET_WEB_TRUSTED_PROXIES: '127.0.0.1' }));
  const router = createSiloFacadeRouter({
    env: ENV,
    store,
    oidc: fakeOidc(),
    logger,
    publicUrl: PUBLIC_URL,
    version: '9.9.9',
    coreBaseUrl: CORE,
    fetchImpl: core.fetchImpl,
    userCore,
    deviceCredentials,
    libraries: { movieLibraryIds: [MOVIE_LIBRARY], vrLibraryIds: [VR_LIBRARY] },
    refreshSessionAccessToken,
    now: clock.now,
    ...overrides,
  });
  app.use(router);
  // server.js: the session middleware, then the activate pages.
  app.use((req, res, next) => {
    req.session = browser.session;
    next();
  });
  app.use(router.activatePages);
  app.use((req, res) => res.status(299).type('text/plain').send('velvet'));
  const server = http.createServer(app);
  servers.push(server);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const { port } = server.address();

  const request = (method, path, { headers = {}, body, form } = {}) =>
    new Promise((resolve, reject) => {
      let payload;
      const extra = {};
      if (form !== undefined) {
        payload = new URLSearchParams(form).toString();
        extra['content-type'] = 'application/x-www-form-urlencoded';
      } else if (body !== undefined) {
        payload = typeof body === 'string' ? body : JSON.stringify(body);
        extra['content-type'] = 'application/json';
      }
      const req = http.request(
        { host: '127.0.0.1', port, method, path, agent: false, headers: { ...extra, ...headers } },
        (res) => {
          const chunks = [];
          res.on('data', (chunk) => chunks.push(chunk));
          res.on('error', reject);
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
  const bearer = (token) => ({ authorization: `Bearer ${token}` });
  const login = (username = ADA.username, password = ADA.code) =>
    request('POST', '/api/v2/auth/login', { body: { username, password } });
  const logged = () =>
    JSON.stringify(Object.values(logger).flatMap((fn) => (fn.mock ? fn.mock.calls : [])));
  return {
    request,
    bearer,
    login,
    clock,
    store,
    deviceCredentials,
    userCore,
    core,
    logger,
    logged,
    browser,
    refreshSessionAccessToken,
  };
}

describe('Silo client discovery', () => {
  it('answers system/info, setup, branding, /health and capability with the decoded shapes', async () => {
    const ctx = await start();
    const info = await ctx.request('GET', '/api/v2/system/info');
    expect(info.status).toBe(200);
    expectShape(info.json, {
      server_version: 'string',
      api_major: 'integer',
      contract_digest: 'string',
      links: 'object',
    });
    expect(info.json.api_major).toBe(2);
    expect(info.json.server_version).toBe('9.9.9');
    expect(info.json.contract_digest).toMatch(/^[0-9a-f]{64}$/);
    expectShape(info.json.links, { openapi: 'string', capabilities: 'string', identity: 'string' });
    // The test request arrives on 127.0.0.1, not the public origin: no request_origin.
    expect(info.json).not.toHaveProperty('request_origin');

    const setup = await ctx.request('GET', '/api/v2/system/setup');
    expect(setup.json).toEqual({ needs_setup: false, wizard_completed: true });

    const branding = await ctx.request('GET', '/api/v2/theme/branding');
    expectShape(branding.json, {
      server_name: 'string',
      login_subtitle: 'string',
      storage_available: 'boolean',
    });
    expect(branding.json.server_name).toBe('Velvet');

    const health = await ctx.request('GET', '/health');
    expect(health.json).toEqual({ status: 'ok', server_name: 'Velvet', server_id: SERVER_ID });

    const capability = await ctx.request('GET', '/api/v2/auth/device/capability');
    expectShape(capability.json, {
      revision: 'string',
      state: 'string',
      remote_playback_handoff: 'boolean',
      protocol_versions: 'array',
    });
    expect(capability.json.state).toBe('available');

    // The existing identity route is kept.
    const identity = await ctx.request('GET', '/api/v2/system/identity');
    expect(identity.json.server_id).toBe(SERVER_ID);
  });

  it('reports request_origin only when the request came to the public origin', async () => {
    const ctx = await start();
    const info = await ctx.request('GET', '/api/v2/system/info', {
      headers: { 'x-forwarded-proto': 'https', 'x-forwarded-host': 'velvet.example.test' },
    });
    expect(info.json.request_origin).toBe(PUBLIC_URL);
  });

  it('lists password login next to the admin OAuth provider', async () => {
    const ctx = await start();
    const res = await ctx.request('GET', '/api/v2/auth/providers');
    expect(res.json.password_login).toBe(true);
    expect(res.json.items).toEqual([
      expect.objectContaining({ id: '1', mode: 'oauth', default: true }),
    ]);
  });

  it('offers no password login while app passwords cannot be checked', async () => {
    const ctx = await start({
      deviceCredentials: { isAvailable: () => false, validateUsernameCode: vi.fn() },
    });
    expect((await ctx.request('GET', '/api/v2/auth/providers')).json.password_login).toBe(false);
  });
});

describe('Silo client password sign-in', () => {
  it('signs in with an app password: TokenPair with every Account member Apple and Android decode', async () => {
    const ctx = await start();
    const res = await ctx.login();
    expect(res.status).toBe(200);
    expect(res.headers['cache-control']).toBe('no-store');
    expectShape(res.json, TOKEN_PAIR);
    expectShape(res.json.user, ACCOUNT);
    expect(res.json.expires_in).toBe(3600);
    expect(res.json.access_token).toMatch(/^vsc_[A-Za-z0-9_-]{43}$/);
    expect(res.json.refresh_token).toMatch(/^vsc_[A-Za-z0-9_-]{43}$/);
    expect(res.json.user).toEqual({
      id: ADA_DIGEST,
      username: ADA.username,
      email: '',
      role: 'user',
      permissions: [],
      download_allowed: false,
    });
    // Checked as the Jellyfin adapter does, with the caller's address as Core's guess-budget key.
    expect(ctx.deviceCredentials.state.calls[0]).toMatchObject({
      username: ADA.username,
      code: ADA.code,
      options: { protocol: 'jellyfin', source: '127.0.0.1' },
    });
    // The app password is sealed in the store, never in the clear.
    const raw = JSON.stringify([...ctx.store.data.values()]);
    expect(raw).not.toContain(ADA.code);
  });

  it('refuses bad, unusable, throttled and unanswered sign-ins with problem documents', async () => {
    const ctx = await start();
    expectProblem(await ctx.login(ADA.username, 'wrong-code'), 401, 'invalid_token');
    ctx.deviceCredentials.state.failure = 'unusable';
    expectProblem(await ctx.login(), 401, 'invalid_token');
    ctx.deviceCredentials.state.failure = 'throttled';
    const throttled = await ctx.login();
    expectProblem(throttled, 429, 'rate_limited');
    expect(throttled.headers['retry-after']).toBe('42');
    ctx.deviceCredentials.state.failure = 'unavailable';
    expectProblem(await ctx.login(), 503, 'service_unavailable');
    ctx.deviceCredentials.state.failure = null;

    expectProblem(
      await ctx.request('POST', '/api/v2/auth/login', { body: { username: ADA.username } }),
      422,
      'validation_failed'
    );
    const malformed = await ctx.request('POST', '/api/v2/auth/login', { body: '{"username":' });
    expectProblem(malformed, 400, 'invalid_request');
    // The admin apps read `error` from the shared refresh route, which parses before it knows the kind.
    const malformedRefresh = await ctx.request('POST', '/api/v2/auth/refresh', { body: '{' });
    expectProblem(malformedRefresh, 400, 'invalid_request');
    expect(malformedRefresh.json.error).toBe('invalid_request');
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/login', {
        body: { username: ADA.username, password: 'x'.repeat(600) },
      }),
      422
    );
    const log = ctx.logged();
    for (const secret of SECRETS) expect(log).not.toContain(secret);
  });
});

describe('Silo client refresh and logout', () => {
  it('rotates refresh tokens, and reusing a spent one revokes the family', async () => {
    const ctx = await start();
    const first = (await ctx.login()).json;
    const refreshed = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: first.refresh_token },
    });
    expect(refreshed.status).toBe(200);
    expectShape(refreshed.json, {
      access_token: 'string',
      refresh_token: 'string',
      expires_in: 'integer',
    });
    expect(refreshed.json.refresh_token).not.toBe(first.refresh_token);
    expect(refreshed.json.access_token).not.toBe(first.access_token);
    // The new access token works; the app password was re-checked with Core.
    expect(ctx.deviceCredentials.state.calls).toHaveLength(2);
    const me = await ctx.request('GET', '/api/v2/account/me', {
      headers: ctx.bearer(refreshed.json.access_token),
    });
    expect(me.status).toBe(200);

    // Replaying the spent refresh token: refused, and the whole family ends.
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: first.refresh_token },
      }),
      401,
      'session_expired'
    );
    expectProblem(
      await ctx.request('GET', '/api/v2/account/me', {
        headers: ctx.bearer(refreshed.json.access_token),
      }),
      401
    );
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: refreshed.json.refresh_token },
      }),
      401
    );
  });

  it('ends the family when the app password was revoked, and keeps the token through an outage', async () => {
    const ctx = await start();
    const first = (await ctx.login()).json;
    ctx.deviceCredentials.state.failure = 'unavailable';
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: first.refresh_token },
      }),
      503
    );
    ctx.deviceCredentials.state.failure = 'throttled';
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: first.refresh_token },
      }),
      429
    );
    ctx.deviceCredentials.state.failure = null;
    const retried = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: first.refresh_token },
    });
    expect(retried.status).toBe(200);

    ctx.deviceCredentials.state.valid.clear();
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: retried.json.refresh_token },
      }),
      401,
      'session_expired'
    );
    expectProblem(
      await ctx.request('GET', '/api/v2/account/me', {
        headers: ctx.bearer(retried.json.access_token),
      }),
      401
    );
  });

  it('expires access tokens after an hour and refresh tokens after 30 days', async () => {
    const ctx = await start();
    const first = (await ctx.login()).json;
    ctx.clock.advance(3601);
    expectProblem(
      await ctx.request('GET', '/api/v2/account/me', { headers: ctx.bearer(first.access_token) }),
      401,
      'unauthenticated'
    );
    ctx.clock.advance(30 * 24 * 3600);
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: first.refresh_token },
      }),
      401
    );
  });

  it('logs out with 204 and ends the family', async () => {
    const ctx = await start();
    const first = (await ctx.login()).json;
    const res = await ctx.request('POST', '/api/v2/auth/logout', {
      headers: ctx.bearer(first.access_token),
    });
    expect(res.status).toBe(204);
    expect(res.text).toBe('');
    expectProblem(
      await ctx.request('GET', '/api/v2/account/me', { headers: ctx.bearer(first.access_token) }),
      401
    );
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/refresh', {
        body: { refresh_token: first.refresh_token },
      }),
      401
    );
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/logout', { headers: ctx.bearer(first.access_token) }),
      401
    );
  });

  it('leaves admin tokens to the admin sign-in and refuses them on user routes', async () => {
    const ctx = await start();
    const adminTokens = createSiloTokenStore({
      store: ctx.store,
      tokenKey: ENV.BLOEM_SILO_TOKEN_KEY,
      now: ctx.clock.now,
    });
    const admin = await adminTokens.issueTokens(
      { subject: 'ak-sub-1', issuer: ISSUER, accountDigest: ADA_DIGEST, username: 'ada' },
      'ak-refresh-1'
    );
    // User routes need a Velvet app password: an admin OAuth token has none.
    expectProblem(
      await ctx.request('GET', '/api/v2/account/me', { headers: ctx.bearer(admin.accessToken) }),
      401
    );
    // An admin refresh token reaches the admin handler (its {"error"} answer, Authentik refused).
    const refresh = await ctx.request('POST', '/api/v2/auth/refresh', {
      body: { refresh_token: 'x'.repeat(43) },
    });
    expect(refresh.status).toBe(401);
    expect(refresh.json).toEqual({ error: 'invalid_token' });
    // Admin logout still works on the shared route.
    const logout = await ctx.request('POST', '/api/v2/auth/logout', {
      headers: ctx.bearer(admin.accessToken),
    });
    expect(logout.status).toBe(204);
    // And a client token never opens an admin route.
    const client = (await ctx.login()).json;
    const status = await ctx.request('GET', '/api/v2/admin/server/status', {
      headers: ctx.bearer(client.access_token),
    });
    expect(status.status).toBe(401);
  });
});

describe('Silo client account, profiles and libraries', () => {
  it('answers account/me, the one profile with all 23 members, and verify-pin', async () => {
    const ctx = await start();
    const { access_token: token } = (await ctx.login()).json;
    const me = await ctx.request('GET', '/api/v2/account/me', {
      headers: { ...ctx.bearer(token), 'x-profile-id': '' },
    });
    expect(me.status).toBe(200);
    expectShape(me.json, ACCOUNT);
    expect(me.json.id).toBe(ADA_DIGEST);

    const profiles = await ctx.request('GET', '/api/v2/profiles', {
      headers: { ...ctx.bearer(token), 'x-profile-id': '' },
    });
    expect(profiles.status).toBe(200);
    expectShape(profiles.json, { items: 'array', avatar_upload_enabled: 'boolean' });
    expect(profiles.json.items).toHaveLength(1);
    expectShape(profiles.json.items[0], PROFILE);
    expect(Object.keys(profiles.json.items[0])).toHaveLength(23);
    expect(profiles.json.items[0]).toMatchObject({
      id: '1',
      has_pin: false,
      is_primary: true,
      avatar_source: 'none',
    });
    expect(profiles.json.page?.has_more).not.toBe(true);

    const pin = await ctx.request('POST', '/api/v2/profiles/1/verify-pin', {
      headers: ctx.bearer(token),
      body: { pin: '0000' },
    });
    expect(pin.status).toBe(200);
    expect(pin.json).toEqual({ valid: true, expires_at: null });
    expectProblem(
      await ctx.request('POST', '/api/v2/profiles/2/verify-pin', {
        headers: ctx.bearer(token),
        body: { pin: '0000' },
      }),
      404,
      'not_found'
    );
  });

  it('refuses user routes without a client token', async () => {
    const ctx = await start();
    for (const path of ['/api/v2/account/me', '/api/v2/profiles', '/api/v2/user/libraries']) {
      expectProblem(await ctx.request('GET', path), 401, 'unauthenticated');
      expectProblem(await ctx.request('GET', path, { headers: ctx.bearer('nonsense') }), 401);
    }
  });

  it('lists Velvet libraries as the user with stable decimal ids and Silo types', async () => {
    const ctx = await start();
    const { access_token: token } = (await ctx.login()).json;
    const res = await ctx.request('GET', '/api/v2/user/libraries', { headers: ctx.bearer(token) });
    expect(res.status).toBe(200);
    expect(res.json.page?.has_more).not.toBe(true);
    for (const item of res.json.items) {
      expectShape(item, { id: 'string', name: 'string', type: 'string', sort_order: 'integer' });
      expect(item.id).toMatch(/^[1-9][0-9]*$/);
      expect(Number(item.id)).toBeLessThanOrEqual(2_147_483_647);
    }
    expect(res.json.items).toEqual([
      { id: '1', name: 'Hardcore', type: 'movies', sort_order: 0 },
      { id: '2', name: 'Scenes', type: 'series', sort_order: 1 },
      { id: '3', name: 'VR', type: 'series', sort_order: 2 },
    ]);
    // Core was asked as the signed-in user (their app password), following its cursor.
    expect(ctx.userCore.state.calls.map((call) => call.query?.cursor)).toEqual([
      undefined,
      'page-2',
    ]);
    expect(ctx.userCore.state.calls[0].credential).toEqual(ADA);
    expect(ctx.userCore.state.calls[0].options).toEqual({ source: '127.0.0.1' });

    // The same ids next time.
    const again = await ctx.request('GET', '/api/v2/user/libraries', {
      headers: ctx.bearer(token),
    });
    expect(again.json.items.map((item) => item.id)).toEqual(['1', '2', '3']);

    ctx.userCore.state.failure = 'unavailable';
    expectProblem(
      await ctx.request('GET', '/api/v2/user/libraries', { headers: ctx.bearer(token) }),
      503,
      'service_unavailable'
    );
  });
});

describe('Silo device-code sign-in', () => {
  const browserSession = () => ({
    user: { ...SESSION_USER },
    tokens: { access_token: 'browser-access-1', refresh_token: 'browser-refresh-1' },
  });

  const startDevice = (ctx, body = { device_name: 'Living room TV', device_platform: 'tvos' }) =>
    ctx.request('POST', '/api/v2/auth/device/start', { body });

  const formToken = (html) => /name="form_token" value="([^"]+)"/.exec(html)?.[1];

  it('starts with 201 and every member Apple requires', async () => {
    const ctx = await start();
    const res = await startDevice(ctx);
    expect(res.status).toBe(201);
    expectShape(res.json, {
      device_code: 'string',
      user_code: 'string',
      match_code: 'string',
      verification_uri: 'string',
      verification_uri_complete: 'string',
      expires_at: 'date',
      expires_in: 'integer',
      interval: 'integer',
      device_name: 'string',
      device_platform: 'string',
      client_purpose: 'string',
      temporary: 'boolean',
    });
    expect(res.json.user_code).toMatch(/^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$/);
    expect(res.json.verification_uri).toBe(`${PUBLIC_URL}/activate`);
    expect(res.json.verification_uri_complete).toBe(
      `${PUBLIC_URL}/activate?code=${res.json.user_code}`
    );
    expect(res.json).toMatchObject({
      expires_in: 600,
      device_name: 'Living room TV',
      device_platform: 'tvos',
      client_purpose: 'device_login',
      temporary: false,
    });

    // An empty body is a device without a name.
    const bare = await ctx.request('POST', '/api/v2/auth/device/start');
    expect(bare.status).toBe(201);
    expect(bare.json.device_name).toBe('Silo app');
    // Remote playback handoff is not offered.
    expectProblem(
      await startDevice(ctx, { client_purpose: 'remote_playback', temporary: true }),
      422,
      'validation_failed'
    );
  });

  it('runs end to end: pending, approve on /activate as the browser user, approved once, consumed', async () => {
    const ctx = await start({ session: null });
    const started = (await startDevice(ctx)).json;
    const poll = () =>
      ctx.request('POST', '/api/v2/auth/device/poll', {
        body: { device_code: started.device_code },
      });

    const pending = await poll();
    expect(pending.status).toBe(200);
    expect(pending.json).toEqual({
      status: 'pending',
      poll_after: 5,
      profile_id: '',
      profile_token: '',
      temporary: false,
    });

    // Signed out: through Velvet's sign-in and back to the code.
    const signedOut = await ctx.request(
      'GET',
      `/activate?code=${encodeURIComponent(started.user_code)}`
    );
    expect(signedOut.status).toBe(303);
    expect(signedOut.headers.location).toBe(
      `/auth/login?returnTo=${encodeURIComponent(`/activate?code=${started.user_code.replace('-', '')}`)}`
    );

    ctx.browser.session = browserSession();
    const form = await ctx.request('GET', '/activate');
    expect(form.status).toBe(200);
    expect(form.headers['content-type']).toMatch(/^text\/html/);
    expect(form.text).toContain('name="code"');
    expect(form.text).not.toMatch(/<script/i);
    expect(form.text).toContain('name="viewport"');

    // A typed code, lower case without the dash, finds the request.
    const typed = started.user_code.replace('-', '').toLowerCase();
    const confirm = await ctx.request('GET', `/activate?code=${typed}`);
    expect(confirm.status).toBe(200);
    expect(confirm.headers['cache-control']).toBe('no-store');
    expect(confirm.headers['referrer-policy']).toBe('no-referrer');
    expect(confirm.text).toContain('Living room TV');
    expect(confirm.text).toContain(started.match_code);
    expect(confirm.text).not.toMatch(/<script/i);
    const token = formToken(confirm.text);
    expect(token).toBeTruthy();

    // Without the form token: refused.
    const forged = await ctx.request('POST', '/activate', {
      form: { code: started.user_code, decision: 'approve' },
    });
    expect(forged.status).toBe(403);
    expect(ctx.core.state.calls).toHaveLength(0);

    const approved = await ctx.request('POST', '/activate', {
      form: { code: started.user_code, decision: 'approve', form_token: token },
    });
    expect(approved.status).toBe(200);
    expect(approved.text).toContain('Device approved');
    // Core made the app password as the browser user, with their own access token.
    expect(ctx.core.state.calls).toEqual([
      {
        path: '/api/v1/account/device-credentials',
        method: 'POST',
        authorization: 'Bearer browser-access-1',
        body: { deviceName: 'Living room TV (Silo)', purpose: 'general' },
      },
    ]);

    const done = await poll();
    expect(done.status).toBe(200);
    expectShape(done.json, {
      status: 'string',
      poll_after: 'integer',
      profile_id: 'string',
      profile_token: 'string',
      temporary: 'boolean',
      tokens: 'object',
    });
    expect(done.json.status).toBe('approved');
    expectShape(done.json.tokens, TOKEN_PAIR);
    expectShape(done.json.tokens.user, ACCOUNT);
    expect(done.json.tokens.user).toMatchObject({
      id: SESSION_DIGEST,
      username: 'ada',
      email: 'ada@example.test',
      role: 'user',
    });

    // The tokens call Core with the new app password.
    const libraries = await ctx.request('GET', '/api/v2/user/libraries', {
      headers: ctx.bearer(done.json.tokens.access_token),
    });
    expect(libraries.status).toBe(200);
    expect(ctx.userCore.state.calls[0].credential).toEqual({
      username: 'velvet-sess01',
      code: 'abcd-efgh-wxyz',
    });
    const profiles = await ctx.request('GET', '/api/v2/profiles', {
      headers: ctx.bearer(done.json.tokens.access_token),
    });
    expect(profiles.json.items[0].name).toBe('Ada Lovelace');

    // Handed out once.
    const again = await poll();
    expect(again.json).toEqual({
      status: 'consumed',
      poll_after: 5,
      profile_id: '',
      profile_token: '',
      temporary: false,
    });
    // The page now says so.
    const after = await ctx.request('GET', `/activate?code=${started.user_code}`);
    expect(after.text).toContain('Already signed in');

    const log = ctx.logged();
    for (const secret of [...SECRETS, started.device_code, started.user_code]) {
      expect(log).not.toContain(secret);
    }
    const raw = JSON.stringify([...ctx.store.data.entries()]);
    expect(raw).not.toContain('abcd-efgh-wxyz');
    expect(raw).not.toContain(started.device_code);
    expect(raw).not.toContain(started.user_code.replace('-', ''));
  });

  it('denies, expires, and answers unknown device codes with 404', async () => {
    const ctx = await start({ session: browserSession() });
    const started = (await startDevice(ctx)).json;
    const confirm = await ctx.request('GET', `/activate?code=${started.user_code}`);
    const denied = await ctx.request('POST', '/activate', {
      form: { code: started.user_code, decision: 'deny', form_token: formToken(confirm.text) },
    });
    expect(denied.text).toContain('Sign-in denied');
    const poll = await ctx.request('POST', '/api/v2/auth/device/poll', {
      body: { device_code: started.device_code },
    });
    expect(poll.json.status).toBe('denied');
    expect(poll.json).not.toHaveProperty('tokens');
    expect(ctx.core.state.calls).toHaveLength(0);

    const late = (await startDevice(ctx)).json;
    ctx.clock.advance(601);
    const expired = await ctx.request('POST', '/api/v2/auth/device/poll', {
      body: { device_code: late.device_code },
    });
    expect(expired.json.status).toBe('expired');
    const page = await ctx.request('GET', `/activate?code=${late.user_code}`);
    expect(page.text).toContain('Code expired');

    expectProblem(
      await ctx.request('POST', '/api/v2/auth/device/poll', {
        body: { device_code: 'x'.repeat(43) },
      }),
      404,
      'not_found'
    );
    expectProblem(
      await ctx.request('POST', '/api/v2/auth/device/poll', { body: {} }),
      422,
      'validation_failed'
    );
    const unknown = await ctx.request('GET', '/activate?code=ABCD-EFGH');
    expect(unknown.text).toContain('not known');
    const malformed = await ctx.request('GET', '/activate?code=%3Cscript%3E');
    expect(malformed.text).toContain('not a valid code');
    expect(malformed.text).not.toContain('<script>');
  });

  it('renews an expired browser access token once, and reports Core refusals on the page', async () => {
    const ctx = await start({ session: browserSession() });
    ctx.browser.session.tokens.access_token = 'browser-access-expired';
    const started = (await startDevice(ctx)).json;
    const confirm = await ctx.request('GET', `/activate?code=${started.user_code}`);
    const token = formToken(confirm.text);
    const approved = await ctx.request('POST', '/activate', {
      form: { code: started.user_code, decision: 'approve', form_token: token },
    });
    expect(approved.text).toContain('Device approved');
    expect(ctx.refreshSessionAccessToken).toHaveBeenCalledTimes(1);
    expect(ctx.core.state.calls.map((call) => call.authorization)).toEqual([
      'Bearer browser-access-expired',
      'Bearer browser-access-2',
    ]);

    // Too many app passwords: the request stays pending, so the person can retry after removing one.
    const second = (await startDevice(ctx)).json;
    ctx.core.state.failure = 'limit';
    const limited = await ctx.request('POST', '/activate', {
      form: { code: second.user_code, decision: 'approve', form_token: token },
    });
    expect(limited.status).toBe(409);
    expect(limited.text).toContain('Settings, Devices');
    ctx.core.state.failure = 'down';
    const down = await ctx.request('POST', '/activate', {
      form: { code: second.user_code, decision: 'approve', form_token: token },
    });
    expect(down.status).toBe(503);
    ctx.core.state.failure = null;
    const retried = await ctx.request('POST', '/activate', {
      form: { code: second.user_code, decision: 'approve', form_token: token },
    });
    expect(retried.text).toContain('Device approved');
    const poll = await ctx.request('POST', '/api/v2/auth/device/poll', {
      body: { device_code: second.device_code },
    });
    expect(poll.json.status).toBe('approved');
  });

  it('sends a signed-out approval back through sign-in', async () => {
    const ctx = await start({ session: { user: { ...SESSION_USER }, tokens: {} } });
    const started = (await startDevice(ctx)).json;
    const res = await ctx.request('POST', '/activate', {
      form: { code: started.user_code, decision: 'approve', form_token: 'x' },
    });
    expect(res.status).toBe(303);
    expect(res.headers.location).toMatch(/^\/auth\/login\?returnTo=%2Factivate%3Fcode%3D/);
  });
});
