// @vitest-environment node
import crypto from 'node:crypto';
import express from 'express';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  createBackchannelLogoutHandler,
  createJwksLoader,
  createLogoutReplayGuard,
  createLogoutTokenVerifier,
  isDeviceCredentialRevocationOnLogoutEnabled,
  readIdTokenSessionClaims,
} from '../oidc-backchannel-logout.js';
import KeyValueSessionStore from '../session-store.js';

const ISSUER = 'https://authentik.example/application/o/velvet/';
const CLIENT_ID = 'velvet-web';
const CLIENT_SECRET = 'authentik-client-secret-0123456789';
const BC_EVENT = 'http://schemas.openid.net/event/backchannel-logout';

const { publicKey, privateKey } = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 });
const jwk = { ...publicKey.export({ format: 'jwk' }), kid: 'key-1', use: 'sig', alg: 'RS256' };

const b64 = (value) => Buffer.from(JSON.stringify(value)).toString('base64url');
const claims = (overrides = {}) => ({
  iss: ISSUER,
  aud: CLIENT_ID,
  iat: Math.floor(Date.now() / 1000),
  jti: crypto.randomUUID(),
  sub: 'oidc-user-1',
  events: { [BC_EVENT]: {} },
  ...overrides,
});
const signRs256 = (payload, { kid = 'key-1', key = privateKey } = {}) => {
  const input = `${b64({ alg: 'RS256', typ: 'logout+jwt', kid })}.${b64(payload)}`;
  return `${input}.${crypto.sign('sha256', Buffer.from(input), key).toString('base64url')}`;
};
const signHs256 = (payload, secret = CLIENT_SECRET) => {
  const input = `${b64({ alg: 'HS256', typ: 'logout+jwt' })}.${b64(payload)}`;
  return `${input}.${crypto.createHmac('sha256', secret).update(input).digest('base64url')}`;
};
const unsigned = (payload) => `${b64({ alg: 'none' })}.${b64(payload)}.`;

const servers = [];
afterEach(async () => {
  await Promise.all(servers.splice(0).map((server) => new Promise((r) => server.close(r))));
});

async function setup({
  jwks = [jwk],
  keyValueStore,
  sessionStore: sessionStoreOverride,
  revokeDevices = false,
  relayLogoutToken = vi.fn(async () => 2),
} = {}) {
  const sessionStore = sessionStoreOverride || {
    destroyByUserId: vi.fn(async () => undefined),
    destroyByOidcSid: vi.fn(async () => 1),
  };
  const logger = { error: vi.fn(), info: vi.fn() };
  const fetchJwks = vi.fn(async () => new Response(JSON.stringify({ keys: jwks })));
  const app = express();
  app.post(
    '/auth/backchannel-logout',
    express.json(),
    express.urlencoded({ extended: false }),
    createBackchannelLogoutHandler({
      expectedIssuer: ISSUER,
      expectedAudience: CLIENT_ID,
      getSessionStore: () => sessionStore,
      revokeDeviceCredentialsOnLogout: revokeDevices,
      relayLogoutToken,
      verifyLogoutToken: createLogoutTokenVerifier({
        clientSecret: CLIENT_SECRET,
        loadJwks: createJwksLoader({
          getJwksUri: async () => 'https://authentik.example/jwks/',
          fetchImpl: fetchJwks,
        }),
      }),
      replayGuard: createLogoutReplayGuard({ store: keyValueStore }),
      logger,
    })
  );
  const server = await new Promise((resolve) => {
    const listener = app.listen(0, '127.0.0.1', () => resolve(listener));
  });
  servers.push(server);
  const url = `http://127.0.0.1:${server.address().port}/auth/backchannel-logout`;
  const post = (logoutToken) =>
    fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({ logout_token: logoutToken }),
    });
  const postJson = (logoutToken) =>
    fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ logout_token: logoutToken }),
    });
  return { sessionStore, fetchJwks, post, postJson, logger, relayLogoutToken };
}

describe('OIDC back-channel logout', () => {
  it('reads the player revocation setting, default off', () => {
    expect(isDeviceCredentialRevocationOnLogoutEnabled({})).toBe(false);
    expect(
      isDeviceCredentialRevocationOnLogoutEnabled({ VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT: '1' })
    ).toBe(false);
    expect(
      isDeviceCredentialRevocationOnLogoutEnabled({ VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT: 'true' })
    ).toBe(true);
  });

  it('relays the verified token itself to Velvet Server when the operator opted in', async () => {
    const { post, relayLogoutToken } = await setup({ revokeDevices: true });
    const token = signRs256(claims());

    expect((await post(token)).status).toBe(200);
    // The raw token, exactly as received: Velvet Server verifies it and derives the account.
    expect(relayLogoutToken).toHaveBeenCalledWith(token);
  });

  it('leaves players alone by default, for sid-only tokens and for forged tokens', async () => {
    const off = await setup();
    expect((await off.post(signRs256(claims()))).status).toBe(200);
    expect(off.relayLogoutToken).not.toHaveBeenCalled();

    const on = await setup({ revokeDevices: true });
    expect((await on.post(signRs256(claims({ sub: undefined, sid: 'op-session-7' })))).status).toBe(
      200
    );
    expect((await on.post(unsigned(claims()))).status).toBe(400);
    expect(on.relayLogoutToken).not.toHaveBeenCalled();
  });

  it('answers 400 so the provider retries when Velvet Server does not confirm', async () => {
    let available = false;
    const relayLogoutToken = vi.fn(async () => {
      if (!available) throw new Error('Media player credentials are unavailable');
      return 1;
    });
    const { post } = await setup({ revokeDevices: true, relayLogoutToken });
    const token = signRs256(claims());

    expect((await post(token)).status).toBe(400);
    available = true;
    expect((await post(token)).status).toBe(200);
    expect(relayLogoutToken).toHaveBeenCalledTimes(2);
  });

  it('destroys the subject’s sessions and leaves media player credentials to Core', async () => {
    const { sessionStore, post } = await setup();

    expect((await post(signRs256(claims()))).status).toBe(200);
    expect(sessionStore.destroyByUserId).toHaveBeenCalledWith('oidc-user-1');
  });

  it('never destroys a session for an unsigned or forged token, after a JWKS check', async () => {
    const { sessionStore, post, postJson } = await setup();

    expect((await post(unsigned(claims()))).status).toBe(400);
    expect((await postJson(unsigned(claims()))).status).toBe(400);
    expect((await post(signHs256(claims(), 'guessed-secret'))).status).toBe(400);
    expect(sessionStore.destroyByUserId).not.toHaveBeenCalled();
  });

  it('accepts a valid signed token as a JSON body too', async () => {
    const { sessionStore, postJson } = await setup();

    expect((await postJson(signRs256(claims()))).status).toBe(200);
    expect(sessionStore.destroyByUserId).toHaveBeenCalledWith('oidc-user-1');
  });

  it('rejects a replayed jti without side effects', async () => {
    const { sessionStore, post } = await setup();
    const token = signRs256(claims());

    expect((await post(token)).status).toBe(200);
    expect((await post(token)).status).toBe(400);
    expect(
      (
        await post(
          signHs256(claims({ jti: JSON.parse(Buffer.from(token.split('.')[1], 'base64url')).jti }))
        )
      ).status
    ).toBe(400);
    expect(sessionStore.destroyByUserId).toHaveBeenCalledTimes(1);
  });

  it('remembers accepted jti values in the key-value store across instances', async () => {
    const values = new Map();
    const keyValueStore = {
      isConnected: true,
      setIfAbsent: vi.fn(async (key, value) =>
        values.has(key) ? false : (values.set(key, value), true)
      ),
      deleteIfEquals: vi.fn(async (key, value) =>
        values.get(key) === value ? values.delete(key) : false
      ),
    };
    const first = await setup({ keyValueStore });
    const second = await setup({ keyValueStore });
    const token = signRs256(claims());

    // Two instances receive the same delivery at once: one ends the sessions, one refuses.
    const statuses = (await Promise.all([first.post(token), second.post(token)])).map(
      (response) => response.status
    );
    expect(statuses.sort()).toEqual([200, 400]);
    expect(
      first.sessionStore.destroyByUserId.mock.calls.length +
        second.sessionStore.destroyByUserId.mock.calls.length
    ).toBe(1);
    expect(keyValueStore.setIfAbsent.mock.calls[0][0]).not.toContain(
      JSON.parse(Buffer.from(token.split('.')[1], 'base64url')).jti
    );
    expect(keyValueStore.setIfAbsent.mock.calls[0][2]).toBeGreaterThan(0);
  });

  it('rejects stale, future and jti-less tokens', async () => {
    const { sessionStore, post } = await setup();
    const now = Math.floor(Date.now() / 1000);

    expect((await post(signRs256(claims({ iat: now - 3600 })))).status).toBe(400);
    expect((await post(signRs256(claims({ iat: now + 3600 })))).status).toBe(400);
    expect((await post(signRs256(claims({ jti: undefined })))).status).toBe(400);
    expect(sessionStore.destroyByUserId).not.toHaveBeenCalled();
  });

  it('bounds the in-memory replay guard', async () => {
    const guard = createLogoutReplayGuard({ maxEntries: 2 });
    expect(await guard.claim('a')).toBe(true);
    expect(await guard.claim('a')).toBe(false);
    expect(await guard.claim('b')).toBe(true);
    expect(await guard.claim('c')).toBe(true);
    expect(guard.size).toBe(2);
  });

  it('accepts HS256 logout tokens signed with the client secret', async () => {
    const { sessionStore, post } = await setup();

    expect((await post(signHs256(claims()))).status).toBe(200);
    expect(sessionStore.destroyByUserId).toHaveBeenCalledWith('oidc-user-1');
  });

  it('refuses unsigned or forged tokens without touching sessions', async () => {
    const { sessionStore, post } = await setup();
    const { privateKey: attackerKey } = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 });

    for (const token of [
      unsigned(claims()),
      signHs256(claims(), 'guessed-secret'),
      signRs256(claims(), { key: attackerKey }),
      signRs256(claims({ exp: Math.floor(Date.now() / 1000) - 3600 })),
    ]) {
      expect((await post(token)).status).toBe(400);
    }
    expect(sessionStore.destroyByUserId).not.toHaveBeenCalled();
  });

  it('refetches the JWKS once for an unknown key id (provider key rotation)', async () => {
    const { fetchJwks, post } = await setup({ jwks: [{ ...jwk, kid: 'rotated' }] });

    expect((await post(signRs256(claims(), { kid: 'key-1' }))).status).toBe(400);
    expect(fetchJwks).toHaveBeenCalledTimes(2);
  });

  it('still validates claims before anything else', async () => {
    const { sessionStore, post } = await setup();

    expect((await post(signRs256(claims({ iss: 'https://evil.example/' })))).status).toBe(400);
    expect((await post(signRs256(claims({ sub: undefined })))).status).toBe(400);
    expect((await post(signRs256(claims({ nonce: 'n' })))).status).toBe(400);
    expect(sessionStore.destroyByUserId).not.toHaveBeenCalled();
  });

  describe('when the session store cannot end the sessions', () => {
    const failingSessionStore = () => ({
      destroyByUserId: vi
        .fn()
        .mockRejectedValueOnce(
          new Error('Session store unavailable: could not destroy the session')
        )
        .mockResolvedValue(1),
      destroyByOidcSid: vi
        .fn()
        .mockRejectedValueOnce(
          new Error('Session store unavailable: could not destroy the session')
        )
        .mockResolvedValue(1),
    });

    it('answers 400 (the spec status for a failed logout) instead of reporting success', async () => {
      const { post, logger } = await setup({ sessionStore: failingSessionStore() });
      const token = signRs256(claims());

      const response = await post(token);

      expect(response.status).toBe(400);
      expect(response.headers.get('cache-control')).toBe('no-store');
      expect(await response.json()).toEqual({ error: 'Session logout failed' });
      const logged = JSON.stringify(logger.error.mock.calls);
      expect(logged).toContain('could not destroy the session');
      expect(logged).not.toContain(token);
      expect(logged).not.toContain(CLIENT_SECRET);
    });

    it('lets the provider retry the same logout token once the store is back', async () => {
      const sessionStore = failingSessionStore();
      const { post } = await setup({ sessionStore });
      const token = signRs256(claims());

      expect((await post(token)).status).toBe(400);
      expect((await post(token)).status).toBe(200);
      expect(sessionStore.destroyByUserId).toHaveBeenCalledTimes(2);
      // Once accepted, the token is a replay again.
      expect((await post(token)).status).toBe(400);
    });

    it('applies to sid-only tokens too', async () => {
      const { post } = await setup({ sessionStore: failingSessionStore() });
      const token = signRs256(claims({ sub: undefined, sid: 'op-session-7' }));

      expect((await post(token)).status).toBe(400);
      expect((await post(token)).status).toBe(200);
    });
  });

  describe('sid-only logout tokens', () => {
    const sidOnly = (overrides = {}) =>
      claims({ sub: undefined, sid: 'op-session-7', ...overrides });

    it('ends exactly the sessions signed in under that provider session', async () => {
      const { sessionStore, post } = await setup();

      expect((await post(signRs256(sidOnly()))).status).toBe(200);
      expect(sessionStore.destroyByOidcSid).toHaveBeenCalledWith('op-session-7');
      expect(sessionStore.destroyByUserId).not.toHaveBeenCalled();
    });

    it('keeps the signature and replay checks', async () => {
      const { sessionStore, post } = await setup();

      expect((await post(unsigned(sidOnly()))).status).toBe(400);
      expect((await post(signHs256(sidOnly(), 'wrong-secret-wrong-secret-0000'))).status).toBe(400);
      const token = signRs256(sidOnly());
      expect((await post(token)).status).toBe(200);
      expect((await post(token)).status).toBe(400);
      expect(sessionStore.destroyByOidcSid).toHaveBeenCalledTimes(1);
    });
  });
});

describe('OIDC session id index', () => {
  const memoryAdapter = () => {
    const data = new Map();
    return {
      data,
      get: async (key) => data.get(key) ?? null,
      set: async (key, value) => void data.set(key, value),
      del: async (key) => void data.delete(key),
      touch: async () => undefined,
      keys: async (pattern) =>
        [...data.keys()].filter((key) => key.startsWith(pattern.slice(0, -1))),
      flushPattern: async () => undefined,
    };
  };

  it('reads sub and sid from the ID token issued at sign-in', () => {
    const idToken = `${b64({ alg: 'RS256' })}.${b64({ sub: 'user-1', sid: 'op-session-7' })}.sig`;

    expect(readIdTokenSessionClaims(idToken)).toEqual({ sub: 'user-1', sid: 'op-session-7' });
    expect(readIdTokenSessionClaims(`${b64({})}.${b64({ sub: 'user-1' })}.sig`)).toEqual({
      sub: 'user-1',
      sid: null,
    });
    expect(readIdTokenSessionClaims('not-a-jwt')).toEqual({ sub: null, sid: null });
    expect(readIdTokenSessionClaims(undefined)).toEqual({ sub: null, sid: null });
  });

  it.each(['destroyByUserId', 'destroyByOidcSid'])(
    '%s fails loudly when the store is disconnected instead of reporting zero sessions',
    async (method) => {
      const adapter = { ...memoryAdapter(), isConnected: false, keys: async () => [] };
      const sessionStore = new KeyValueSessionStore({ store: adapter });

      await expect(sessionStore[method]('user-1')).rejects.toThrow(/unavailable/);
    }
  );

  it.each(['destroyByUserId', 'destroyByOidcSid'])(
    '%s fails when a matching session could not be deleted',
    async (method) => {
      const adapter = memoryAdapter();
      adapter.del = async () => false;
      adapter.data.set('sess:a', { user: { id: 'user-1' }, oidcSid: 'user-1' });
      const sessionStore = new KeyValueSessionStore({ store: adapter });

      await expect(sessionStore[method]('user-1')).rejects.toThrow(/could not destroy/);
    }
  );

  it.each(['destroyByUserId', 'destroyByOidcSid'])(
    '%s reads with the strict adapter methods so a failed scan or read is not "no match"',
    async (method) => {
      const adapter = memoryAdapter();
      adapter.data.set('sess:a', { user: { id: 'user-1' }, oidcSid: 'user-1' });
      adapter.keys = async () => [];
      adapter.keysStrict = async () => {
        throw new Error('Redis SCAN failed');
      };
      const sessionStore = new KeyValueSessionStore({ store: adapter });
      await expect(sessionStore[method]('user-1')).rejects.toThrow('Redis SCAN failed');

      delete adapter.keysStrict;
      adapter.keys = async () => ['sess:a'];
      adapter.get = async () => null;
      adapter.getStrict = async () => {
        throw new Error('Redis is not connected');
      };
      await expect(sessionStore[method]('user-1')).rejects.toThrow('Redis is not connected');
    }
  );

  it('destroys only the sessions recorded under the provider session id', async () => {
    const adapter = memoryAdapter();
    const sessionStore = new KeyValueSessionStore({ store: adapter });
    adapter.data.set('sess:a', { user: { id: 'user-1' }, oidcSid: 'op-session-7' });
    adapter.data.set('sess:b', { user: { id: 'user-1' }, oidcSid: 'op-session-8' });
    adapter.data.set('sess:c', { user: { id: 'user-2' }, oidcSid: 'op-session-7' });
    adapter.data.set('sess:d', { user: { id: 'user-3' } });

    expect(await sessionStore.destroyByOidcSid('op-session-7')).toBe(2);
    expect([...adapter.data.keys()].sort()).toEqual(['sess:b', 'sess:d']);
    expect(await sessionStore.destroyByOidcSid('')).toBe(0);
  });
});
