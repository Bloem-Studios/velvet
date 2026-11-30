// @vitest-environment node
import crypto from 'node:crypto';
import { describe, expect, it } from 'vitest';

import {
  openSecret,
  pkceS256,
  randomToken,
  sealSecret,
  sha256b64url,
  signPoster,
  verifyPoster,
} from '../crypto.js';
import { createSiloTokenStore, SiloTokenStoreError } from '../tokenStore.js';
import { fakeClock, fakeStore } from './helpers/memoryStore.js';

const TOKEN_KEY = crypto.randomBytes(32).toString('base64');
const POSTER_KEY = crypto.randomBytes(32).toString('base64');
const AK_REFRESH = 'authentik-refresh-PLAINTEXT-7f3a9c';

const identity = Object.freeze({
  subject: 'ak-sub-1',
  issuer: 'https://auth.example.test/application/o/velvet/',
  accountDigest: 'digest-abc',
  displayName: 'Ada Admin',
  email: 'ada@example.test',
  username: 'ada',
});

function setup() {
  const clock = fakeClock();
  const store = fakeStore(clock);
  const tokens = createSiloTokenStore({ store, tokenKey: TOKEN_KEY, now: clock.now });
  return { clock, store, tokens };
}

const verifier = 'v'.repeat(20) + crypto.randomBytes(24).toString('base64url');

describe('crypto primitives', () => {
  it('randomToken is 32 random bytes in base64url', () => {
    const a = randomToken();
    expect(a).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(Buffer.from(a, 'base64url')).toHaveLength(32);
    expect(randomToken()).not.toBe(a);
  });

  it('sha256b64url and pkceS256 match RFC 7636 appendix B', () => {
    expect(pkceS256('dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk')).toBe(
      'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM'
    );
    expect(sha256b64url('abc')).toBe('ungWv48Bz-pBQUDeXa4iI7ADYaOWF3qctBD_YfIAFa0');
  });

  it('sealSecret round-trips, is randomized, and rejects tampering or the wrong key', () => {
    const sealed = sealSecret(AK_REFRESH, TOKEN_KEY);
    expect(sealed).toMatch(/^[A-Za-z0-9_-]+$/);
    expect(sealed).not.toContain(AK_REFRESH);
    expect(Buffer.from(sealed, 'base64url').length).toBe(12 + 16 + Buffer.byteLength(AK_REFRESH));
    expect(sealSecret(AK_REFRESH, TOKEN_KEY)).not.toBe(sealed);
    expect(openSecret(sealed, TOKEN_KEY)).toBe(AK_REFRESH);

    const bytes = Buffer.from(sealed, 'base64url');
    bytes[bytes.length - 1] ^= 1;
    expect(() => openSecret(bytes.toString('base64url'), TOKEN_KEY)).toThrow();
    expect(() => openSecret(sealed, crypto.randomBytes(32).toString('base64'))).toThrow();
    expect(() => sealSecret(AK_REFRESH, crypto.randomBytes(16).toString('base64'))).toThrow();
  });
});

describe('createSiloTokenStore', () => {
  it('requires a 32-byte token key', () => {
    const clock = fakeClock();
    expect(() =>
      createSiloTokenStore({ store: fakeStore(clock), tokenKey: 'c2hvcnQ=', now: clock.now })
    ).toThrow();
  });

  it('test_flow_single_use_and_expiry', async () => {
    const { clock, store, tokens } = setup();
    const challenge = pkceS256(verifier);

    const flowId = await tokens.createFlow({ codeChallenge: challenge, appState: 'app-state-1' });
    expect(flowId).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(await tokens.takeFlow(flowId)).toEqual({
      codeChallenge: challenge,
      appState: 'app-state-1',
    });
    expect(await tokens.takeFlow(flowId)).toBeNull();
    expect(await tokens.takeFlow('not-a-flow')).toBeNull();

    // Concurrent takers: exactly one wins.
    const raced = await tokens.createFlow({ codeChallenge: challenge, appState: 's' });
    const results = await Promise.all([tokens.takeFlow(raced), tokens.takeFlow(raced)]);
    expect(results.filter(Boolean)).toHaveLength(1);

    const fresh = await tokens.createFlow({ codeChallenge: challenge, appState: 'a' });
    clock.advance(599);
    const late = await tokens.createFlow({ codeChallenge: challenge, appState: 'b' });
    clock.advance(2); // fresh is now 601 s old, late 2 s
    expect(await tokens.takeFlow(fresh)).toBeNull();
    expect(await tokens.takeFlow(late)).not.toBeNull();

    // Only hashes of flow ids are keys.
    for (const key of store.data.keys()) {
      expect(key.startsWith('bloem:silo:')).toBe(true);
      expect(key).not.toContain(flowId);
    }
  });

  it('test_completion_code_pkce_and_single_use', async () => {
    const { clock, store, tokens } = setup();
    const codeChallenge = pkceS256(verifier);
    const make = () =>
      tokens.createCompletionCode({ codeChallenge, identity, authentikRefreshToken: AK_REFRESH });

    const code = await make();
    expect(code).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(await tokens.redeemCompletionCode(code, verifier)).toEqual({
      identity,
      authentikRefreshToken: AK_REFRESH,
    });
    expect(await tokens.redeemCompletionCode(code, verifier)).toBeNull();

    // A wrong verifier fails and burns the code.
    const guessed = await make();
    expect(
      await tokens.redeemCompletionCode(guessed, 'wrong-verifier-' + 'x'.repeat(40))
    ).toBeNull();
    expect(await tokens.redeemCompletionCode(guessed, verifier)).toBeNull();
    expect(await tokens.redeemCompletionCode(await make(), undefined)).toBeNull();

    // Concurrent redeems: exactly one wins.
    const raced = await make();
    const results = await Promise.all([
      tokens.redeemCompletionCode(raced, verifier),
      tokens.redeemCompletionCode(raced, verifier),
    ]);
    expect(results.filter(Boolean)).toHaveLength(1);

    const justInTime = await make();
    const tooLate = await make();
    clock.advance(59);
    expect(await tokens.redeemCompletionCode(justInTime, verifier)).not.toBeNull();
    clock.advance(2); // 61 s
    expect(await tokens.redeemCompletionCode(tooLate, verifier)).toBeNull();

    for (const key of store.data.keys()) {
      expect(key.startsWith('bloem:silo:')).toBe(true);
      expect(key).not.toContain(code);
    }
  });

  it('test_issue_and_verify_access_token_expiry', async () => {
    const { clock, store, tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    expect(issued.expiresIn).toBe(3600);
    expect(issued.accessToken).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(issued.refreshToken).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(issued.refreshToken).not.toBe(issued.accessToken);

    expect(await tokens.verifyAccessToken(issued.accessToken)).toEqual(identity);
    expect(await tokens.verifyAccessToken(issued.refreshToken)).toBeNull();
    expect(await tokens.verifyAccessToken('')).toBeNull();
    expect(await tokens.verifyAccessToken(undefined)).toBeNull();

    clock.advance(3599);
    expect(await tokens.verifyAccessToken(issued.accessToken)).toEqual(identity);
    clock.advance(1);
    expect(await tokens.verifyAccessToken(issued.accessToken)).toBeNull();

    for (const key of store.data.keys()) {
      expect(key.startsWith('bloem:silo:')).toBe(true);
      expect(key).not.toContain(issued.accessToken);
      expect(key).not.toContain(issued.refreshToken);
    }
  });

  it('test_refresh_rotates', async () => {
    const { clock, tokens } = setup();
    const first = await tokens.issueTokens(identity, AK_REFRESH);

    clock.advance(30 * 86400 - 1);
    const used = await tokens.useRefreshToken(first.refreshToken);
    expect(used).toMatchObject({ identity, authentikRefreshToken: AK_REFRESH });
    expect(typeof used.familyId).toBe('string');

    const renamed = { ...identity, displayName: 'Ada Renamed' };
    const second = await tokens.issueTokens(renamed, 'authentik-refresh-2', used.familyId);
    expect(second.refreshToken).not.toBe(first.refreshToken);
    expect(second.accessToken).not.toBe(first.accessToken);
    expect(await tokens.verifyAccessToken(second.accessToken)).toEqual(renamed);

    const again = await tokens.useRefreshToken(second.refreshToken);
    expect(again).toEqual({
      identity: renamed,
      authentikRefreshToken: 'authentik-refresh-2',
      familyId: used.familyId,
    });

    // Refresh tokens expire after 30 days.
    const third = await tokens.issueTokens(identity, AK_REFRESH, used.familyId);
    clock.advance(30 * 86400);
    expect(await tokens.useRefreshToken(third.refreshToken)).toBeNull();
    expect(await tokens.useRefreshToken('unknown')).toBeNull();
  });

  it('test_refresh_reuse_revokes_family', async () => {
    const { tokens } = setup();
    const other = await tokens.issueTokens({ ...identity, subject: 'someone-else' }, 'ak-other');

    const first = await tokens.issueTokens(identity, AK_REFRESH);
    const used = await tokens.useRefreshToken(first.refreshToken);
    const second = await tokens.issueTokens(identity, AK_REFRESH, used.familyId);
    expect(await tokens.verifyAccessToken(second.accessToken)).toEqual(identity);

    // Replaying the already-used token is a theft signal: null, and the whole family dies.
    expect(await tokens.useRefreshToken(first.refreshToken)).toBeNull();
    expect(await tokens.verifyAccessToken(second.accessToken)).toBeNull();
    expect(await tokens.verifyAccessToken(first.accessToken)).toBeNull();
    expect(await tokens.useRefreshToken(second.refreshToken)).toBeNull();

    // A revoked family cannot be resurrected by a late rotation.
    await expect(tokens.issueTokens(identity, AK_REFRESH, used.familyId)).rejects.toBeInstanceOf(
      SiloTokenStoreError
    );

    // Other families are untouched.
    expect(await tokens.verifyAccessToken(other.accessToken)).toMatchObject({
      subject: 'someone-else',
    });
    expect(await tokens.useRefreshToken(other.refreshToken)).not.toBeNull();
  });

  it('concurrent use of one refresh token: at most one result, and the family is revoked', async () => {
    const { tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const results = await Promise.all([
      tokens.useRefreshToken(issued.refreshToken),
      tokens.useRefreshToken(issued.refreshToken),
    ]);
    // Exactly one call claims the token; the other is a replay and revokes the family, which can
    // land before or after the claimant reads it. Either way nothing can rotate afterwards.
    expect(results.filter(Boolean).length).toBeLessThanOrEqual(1);
    expect(await tokens.verifyAccessToken(issued.accessToken)).toBeNull();
    const familyId = results.find(Boolean)?.familyId;
    if (familyId) {
      await expect(tokens.issueTokens(identity, AK_REFRESH, familyId)).rejects.toBeInstanceOf(
        SiloTokenStoreError
      );
    }
  });

  it('revokeFamily ends every token of the family', async () => {
    const { tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const used = await tokens.useRefreshToken(issued.refreshToken);
    const next = await tokens.issueTokens(identity, AK_REFRESH, used.familyId);
    await tokens.revokeFamily(used.familyId);
    expect(await tokens.verifyAccessToken(next.accessToken)).toBeNull();
    expect(await tokens.useRefreshToken(next.refreshToken)).toBeNull();
  });

  it('fails closed when the store refuses a write', async () => {
    const clock = fakeClock();
    const store = { ...fakeStore(clock), set: async () => false };
    const tokens = createSiloTokenStore({ store, tokenKey: TOKEN_KEY, now: clock.now });
    await expect(tokens.issueTokens(identity, AK_REFRESH)).rejects.toBeInstanceOf(
      SiloTokenStoreError
    );
    await expect(
      tokens.createFlow({ codeChallenge: pkceS256(verifier), appState: 's' })
    ).rejects.toBeInstanceOf(SiloTokenStoreError);
  });

  it('a changed token key makes sealed values unusable without throwing', async () => {
    const { clock, store, tokens } = setup();
    const codeChallenge = pkceS256(verifier);
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const code = await tokens.createCompletionCode({
      codeChallenge,
      identity,
      authentikRefreshToken: AK_REFRESH,
    });
    const rekeyed = createSiloTokenStore({
      store,
      tokenKey: crypto.randomBytes(32).toString('base64'),
      now: clock.now,
    });
    expect(await rekeyed.useRefreshToken(issued.refreshToken)).toBeNull();
    expect(await rekeyed.redeemCompletionCode(code, verifier)).toBeNull();
  });

  it('test_authentik_refresh_token_is_encrypted_at_rest', async () => {
    const { store, tokens } = setup();
    const code = await tokens.createCompletionCode({
      codeChallenge: pkceS256(verifier),
      identity,
      authentikRefreshToken: AK_REFRESH,
    });
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const used = await tokens.useRefreshToken(issued.refreshToken);
    await tokens.issueTokens(identity, 'authentik-refresh-ROTATED-91b2', used.familyId);

    const everything = store.rawValues().flat().join('\n');
    expect(everything).not.toContain(AK_REFRESH);
    expect(everything).not.toContain('authentik-refresh-ROTATED-91b2');
    expect(everything).not.toContain(code);
    expect(everything).not.toContain(issued.accessToken);
    expect(everything).not.toContain(issued.refreshToken);
    expect(everything).toContain('authentikRefreshTokenSealed');
  });
});

describe('poster signatures', () => {
  it('test_poster_signature_and_expiry', () => {
    const now = 1_800_000_000;
    const sceneId = '6f1c2b2e-9d0a-4c55-8a39-0e4b8f6c1d21';
    const libraryId = '0b9e5d0c-1f7a-4a8e-9c1d-2e3f4a5b6c7d';
    const token = signPoster({ sceneId, libraryId, exp: now + 3600 }, POSTER_KEY);

    const [payload, sig] = token.split('.');
    expect(Buffer.from(payload, 'base64url').toString()).toBe(
      `${sceneId}|${libraryId}|${now + 3600}`
    );
    expect(sig).toBe(
      crypto
        .createHmac('sha256', Buffer.from(POSTER_KEY, 'base64'))
        .update(payload)
        .digest('base64url')
    );

    expect(verifyPoster(token, POSTER_KEY, now)).toEqual({ sceneId, libraryId });
    expect(verifyPoster(token, POSTER_KEY, now + 3599)).toEqual({ sceneId, libraryId });
    expect(verifyPoster(token, POSTER_KEY, now + 3600)).toBeNull();

    // Wrong key, tampered payload or signature, malformed tokens.
    expect(verifyPoster(token, crypto.randomBytes(32).toString('base64'), now)).toBeNull();
    const forged = Buffer.from(`${sceneId}|other-library|${now + 3600}`).toString('base64url');
    expect(verifyPoster(`${forged}.${sig}`, POSTER_KEY, now)).toBeNull();
    const flipped = (sig[0] === 'A' ? 'B' : 'A') + sig.slice(1);
    expect(verifyPoster(`${payload}.${flipped}`, POSTER_KEY, now)).toBeNull();
    for (const bad of ['', 'abc', `${payload}.`, `.${sig}`, `${payload}.${sig}.x`, null, 42]) {
      expect(verifyPoster(bad, POSTER_KEY, now)).toBeNull();
    }
    const twoFields = Buffer.from(`${sceneId}|${now + 3600}`).toString('base64url');
    const twoSig = crypto
      .createHmac('sha256', Buffer.from(POSTER_KEY, 'base64'))
      .update(twoFields)
      .digest('base64url');
    expect(verifyPoster(`${twoFields}.${twoSig}`, POSTER_KEY, now)).toBeNull();

    expect(() => signPoster({ sceneId: 'a|b', libraryId, exp: now }, POSTER_KEY)).toThrow();
    expect(() => signPoster({ sceneId, libraryId, exp: 'soon' }, POSTER_KEY)).toThrow();
  });
});

describe('hardening', () => {
  it('refuses a store without setIfAbsent (keyValueStore by mistake)', () => {
    const clock = fakeClock();
    const { setIfAbsent: _omit, ...withoutClaim } = fakeStore(clock);
    expect(() =>
      createSiloTokenStore({ store: withoutClaim, tokenKey: TOKEN_KEY, now: clock.now })
    ).toThrow(/setIfAbsent/);
  });

  it('refuses a malformed key even if it would decode to 32 bytes', () => {
    const clock = fakeClock();
    const garbled = `${TOKEN_KEY.slice(0, 10)}!!${TOKEN_KEY.slice(10)}`;
    expect(() =>
      createSiloTokenStore({ store: fakeStore(clock), tokenKey: garbled, now: clock.now })
    ).toThrow();
  });

  it('never reads a failed strict read of the revocation marker as "not revoked"', async () => {
    const { store, tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const get = store.getStrict.bind(store);
    store.getStrict = async (key) => {
      if (key.includes('family-revoked')) throw new Error('Redis is not connected');
      return get(key);
    };
    await expect(tokens.verifyAccessToken(issued.accessToken)).rejects.toMatchObject({
      code: 'read_failed',
    });
  });

  it('refuses a store without getStrict', () => {
    const clock = fakeClock();
    const { getStrict, ...lenient } = fakeStore(clock);
    expect(getStrict).toBeTypeOf('function');
    expect(() =>
      createSiloTokenStore({ store: lenient, tokenKey: TOKEN_KEY, now: clock.now })
    ).toThrow(/getStrict/);
  });

  it('an outage at the family read does not spend the refresh token', async () => {
    const { store, tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    const get = store.getStrict.bind(store);
    store.getStrict = async (key) => {
      if (key.includes(':family:')) throw new Error('Redis is not connected');
      return get(key);
    };
    await expect(tokens.useRefreshToken(issued.refreshToken)).rejects.toMatchObject({
      code: 'read_failed',
    });
    store.getStrict = get;
    expect(await tokens.useRefreshToken(issued.refreshToken)).toMatchObject({ identity });
  });

  it('a store outage is an error, not "no such token", and spends nothing', async () => {
    const { store, tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    store.down = true;
    for (const attempt of [
      () => tokens.verifyAccessToken(issued.accessToken),
      () => tokens.useRefreshToken(issued.refreshToken),
      () => tokens.revokeAccessTokenFamily(issued.accessToken),
    ]) {
      await expect(attempt()).rejects.toMatchObject({ code: 'read_failed' });
    }
    store.down = false;
    // Back up: the same tokens still work, and the refresh token was not burned.
    expect(await tokens.verifyAccessToken(issued.accessToken)).toEqual(identity);
    expect(await tokens.useRefreshToken(issued.refreshToken)).toMatchObject({ identity });
  });
});

describe('additions for sign-in (Task 2)', () => {
  it('a flow keeps the Authentik nonce and hands it back once', async () => {
    const { tokens } = setup();
    const flowId = await tokens.createFlow({
      codeChallenge: pkceS256(verifier),
      appState: 'app-state',
      nonce: 'nonce-1',
    });
    expect(await tokens.takeFlow(flowId)).toEqual({
      codeChallenge: pkceS256(verifier),
      appState: 'app-state',
      nonce: 'nonce-1',
    });
    expect(await tokens.takeFlow(flowId)).toBeNull();
  });

  it('a flow keeps the binder hash and the Authentik PKCE verifier (sealed)', async () => {
    const { store, tokens } = setup();
    const flowId = await tokens.createFlow({
      codeChallenge: pkceS256(verifier),
      appState: 'app-state',
      nonce: 'nonce-1',
      binderHash: sha256b64url('binder'),
      authentikCodeVerifier: 'authentik-pkce-PLAINTEXT-5e1d',
    });
    for (const [key, raw] of store.rawValues()) {
      expect(key + raw).not.toContain('authentik-pkce-PLAINTEXT-5e1d');
    }
    expect(await tokens.takeFlow(flowId)).toEqual({
      codeChallenge: pkceS256(verifier),
      appState: 'app-state',
      nonce: 'nonce-1',
      binderHash: sha256b64url('binder'),
      authentikCodeVerifier: 'authentik-pkce-PLAINTEXT-5e1d',
    });
  });

  it('a completion code carries the Authentik access token sealed, for the profile push', async () => {
    const { store, tokens } = setup();
    const code = await tokens.createCompletionCode({
      codeChallenge: pkceS256(verifier),
      identity,
      authentikRefreshToken: AK_REFRESH,
      authentikAccessToken: 'authentik-access-PLAINTEXT-91c2',
    });
    for (const [key, raw] of store.rawValues()) {
      expect(key + raw).not.toContain('authentik-access-PLAINTEXT-91c2');
    }
    const redeemed = await tokens.redeemCompletionCode(code, verifier);
    expect(redeemed.authentikAccessToken).toBe('authentik-access-PLAINTEXT-91c2');
    expect(redeemed.authentikRefreshToken).toBe(AK_REFRESH);
  });

  it('revokeAccessTokenFamily ends the family of a live access token', async () => {
    const { tokens } = setup();
    const issued = await tokens.issueTokens(identity, AK_REFRESH);
    expect(await tokens.revokeAccessTokenFamily('not-a-token')).toBe(false);
    expect(await tokens.revokeAccessTokenFamily(issued.accessToken)).toBe(true);
    expect(await tokens.verifyAccessToken(issued.accessToken)).toBeNull();
    expect(await tokens.useRefreshToken(issued.refreshToken)).toBeNull();
    expect(await tokens.revokeAccessTokenFamily(issued.accessToken)).toBe(false);
  });
});
