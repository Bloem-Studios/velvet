import {
  assertKey,
  openSecret,
  pkceS256,
  randomToken,
  safeEqual,
  sealSecret,
  sha256b64url,
} from './crypto.js';

// Bloem: the Silo façade's token store on the gateway's key-value store (src/server/redis.js).
//
// Keys hold only SHA-256 hashes of bearer values (flow ids, completion codes, access and refresh
// tokens). `get`/`set` JSON-encode values; single use is made atomic with `setIfAbsent` (SET NX EX)
// claim keys, never a get-then-del. A family (one per sign-in) holds the identity and the sealed
// Authentik refresh token; access and refresh records only point at it, so revoking the family
// ends every token in it.
//
// Silo client apps (clientAuth.js) get a second kind of family: `{kind: 'client', account,
// credentialSealed, createdAt}`, the Velvet app password (device credential) sealed with the token
// key. Their tokens carry CLIENT_TOKEN_PREFIX, so the routes tell the kinds apart without a lookup,
// and the admin functions (verifyAccessToken, useRefreshToken) never accept a client family (it has
// no `identity`), nor the client functions an admin family.

export const ACCESS_TOKEN_TTL_SECONDS = 3600;
export const REFRESH_TOKEN_TTL_SECONDS = 30 * 24 * 3600;
export const COMPLETION_CODE_TTL_SECONDS = 60;
export const FLOW_TTL_SECONDS = 10 * 60;
// A family outlives its newest refresh token a little, so a rotation that starts just before the
// refresh token expires still finds it. The revocation marker outlives every token it covers.
const FAMILY_TTL_SECONDS = REFRESH_TOKEN_TTL_SECONDS + 3600;

const PREFIX = 'bloem:silo:';
const TOKEN_PATTERN = /^[A-Za-z0-9_-]{43}$/;
// Client app tokens: the prefix and 32 random bytes in base64url.
export const CLIENT_TOKEN_PREFIX = 'vsc_';
export const CLIENT_TOKEN_PATTERN = /^vsc_[A-Za-z0-9_-]{43}$/;
const ACCOUNT_DIGEST = /^[0-9a-f]{64}$/;
// RFC 7636 section 4.1.
const VERIFIER_PATTERN = /^[A-Za-z0-9._~-]{43,128}$/;

/** A write the store refused or failed, or a rotation into a revoked family. Fail closed. */
export class SiloTokenStoreError extends Error {
  constructor(code) {
    super(`Silo token store: ${code}`);
    this.name = 'SiloTokenStoreError';
    this.code = code;
  }
}

const isNonEmptyString = (value) => typeof value === 'string' && value !== '';

const pickIdentity = (identity) => {
  if (!identity || !isNonEmptyString(identity.subject) || !isNonEmptyString(identity.issuer)) {
    throw new TypeError('identity needs subject and issuer');
  }
  return {
    subject: identity.subject,
    issuer: identity.issuer,
    accountDigest: identity.accountDigest ?? null,
    displayName: identity.displayName ?? null,
    email: identity.email ?? null,
    username: identity.username ?? null,
  };
};

const pickAccount = (account) => {
  if (
    !account ||
    typeof account.accountDigest !== 'string' ||
    !ACCOUNT_DIGEST.test(account.accountDigest)
  ) {
    throw new TypeError('account needs a Velvet account digest');
  }
  const optional = (value) => (isNonEmptyString(value) ? value : null);
  return {
    accountDigest: account.accountDigest,
    username: optional(account.username),
    displayName: optional(account.displayName),
    email: optional(account.email),
  };
};

const pickCredential = (credential) => {
  if (!credential || !isNonEmptyString(credential.username) || !isNonEmptyString(credential.code)) {
    throw new TypeError('credential needs username and code');
  }
  return { username: credential.username, code: credential.code };
};

export function createSiloTokenStore({ store, tokenKey, now = () => Date.now() }) {
  if (!store || typeof store.setIfAbsent !== 'function' || typeof store.getStrict !== 'function') {
    // redisClient, not keyValueStore: single use rests on an atomic set-if-absent, and a read
    // that fails must throw (getStrict), never pass for "no record" or "not revoked".
    throw new TypeError('createSiloTokenStore needs a store with setIfAbsent and getStrict');
  }
  assertKey(tokenKey, 'token key');

  const keys = {
    flow: (id) => `${PREFIX}flow:${sha256b64url(id)}`,
    flowTaken: (id) => `${PREFIX}flow-taken:${sha256b64url(id)}`,
    code: (code) => `${PREFIX}code:${sha256b64url(code)}`,
    codeUsed: (code) => `${PREFIX}code-used:${sha256b64url(code)}`,
    access: (token) => `${PREFIX}access:${sha256b64url(token)}`,
    refresh: (token) => `${PREFIX}refresh:${sha256b64url(token)}`,
    refreshUsed: (token) => `${PREFIX}refresh-used:${sha256b64url(token)}`,
    family: (familyId) => `${PREFIX}family:${familyId}`,
    familyRevoked: (familyId) => `${PREFIX}family-revoked:${familyId}`,
  };

  const nowMs = () => now();
  const isLive = (record) => Boolean(record) && Number(record.expiresAt) > nowMs();
  const secondsLeft = (expiresAt) => Math.max(1, Math.ceil((expiresAt - nowMs()) / 1000));

  async function put(key, value, ttlSeconds) {
    let ok;
    try {
      ok = await store.set(key, value, ttlSeconds);
    } catch {
      ok = false;
    }
    if (ok === false) throw new SiloTokenStoreError('write_failed');
  }

  /**
   * A record read. Strict where the store can (redis.js getStrict throws when Valkey is down), so
   * an outage is SiloTokenStoreError (503, the app retries) instead of "no such token" (401, the
   * app drops to sign-in). Never fails open: an error is never read as a live record.
   */
  async function read(key) {
    try {
      return await store.getStrict(key);
    } catch {
      throw new SiloTokenStoreError('read_failed');
    }
  }

  /** True when this call claimed the key (SET NX EX). The value is JSON so `get` can read it. */
  async function claim(key, value, ttlSeconds) {
    try {
      return (await store.setIfAbsent(key, JSON.stringify(value), ttlSeconds)) === true;
    } catch {
      throw new SiloTokenStoreError('claim_failed');
    }
  }

  async function drop(key) {
    try {
      await store.del(key);
    } catch {
      // The claim key already blocks reuse; the record expires on its own.
    }
  }

  /** The sealed Authentik refresh token, or null when it no longer opens (changed key, damage). */
  const tryOpen = (sealed) => {
    try {
      return openSecret(sealed, tokenKey);
    } catch {
      return null;
    }
  };

  async function revokeFamily(familyId) {
    if (!isNonEmptyString(familyId)) return;
    // The marker is written once and never overwritten, so a rotation racing the revocation
    // cannot bring the family back. The family record loses its sealed Authentik token.
    await claim(keys.familyRevoked(familyId), { revokedAt: nowMs() }, FAMILY_TTL_SECONDS);
    await put(keys.family(familyId), { revoked: true }, FAMILY_TTL_SECONDS);
  }

  /** The live, unrevoked family record, or null. */
  async function readFamily(familyId) {
    if (!isNonEmptyString(familyId)) return null;
    // Both reads are strict (read): a failed read of the revocation marker never passes for
    // "not revoked"; it is SiloTokenStoreError.
    const [family, revoked] = await Promise.all([
      read(keys.family(familyId)),
      read(keys.familyRevoked(familyId)),
    ]);
    if (revoked || !family || family.revoked || !family.identity) return null;
    return family;
  }

  /** The live, unrevoked client family record, or null. */
  async function readClientFamily(familyId) {
    if (!isNonEmptyString(familyId)) return null;
    const [family, revoked] = await Promise.all([
      read(keys.family(familyId)),
      read(keys.familyRevoked(familyId)),
    ]);
    if (revoked || !family || family.revoked || family.kind !== 'client' || !family.account) {
      return null;
    }
    return family;
  }

  /** The sealed app password, or null when it no longer opens. */
  const openCredential = (sealed) => {
    const opened = typeof sealed === 'string' ? tryOpen(sealed) : null;
    if (!opened) return null;
    try {
      return pickCredential(JSON.parse(opened));
    } catch {
      return null;
    }
  };

  return {
    // `nonce` is the OIDC nonce of the flow's Authentik request (not a secret: it comes back in
    // the ID token); the flow id itself is the Authentik `state`. `binderHash` is the SHA-256 of
    // the browser-binding cookie the start set (the callback must present it), and
    // `authentikCodeVerifier` the PKCE verifier of the Authentik leg, stored sealed.
    async createFlow({
      codeChallenge,
      appState,
      nonce = null,
      binderHash = null,
      authentikCodeVerifier = null,
    }) {
      if (!isNonEmptyString(codeChallenge) || !isNonEmptyString(appState)) {
        throw new TypeError('createFlow needs codeChallenge and appState');
      }
      const flowId = randomToken();
      const expiresAt = nowMs() + FLOW_TTL_SECONDS * 1000;
      await put(
        keys.flow(flowId),
        {
          codeChallenge,
          appState,
          nonce,
          binderHash,
          authentikCodeVerifierSealed: isNonEmptyString(authentikCodeVerifier)
            ? sealSecret(authentikCodeVerifier, tokenKey)
            : null,
          expiresAt,
        },
        FLOW_TTL_SECONDS
      );
      return flowId;
    },

    async takeFlow(flowId) {
      if (!isNonEmptyString(flowId)) return null;
      const record = await read(keys.flow(flowId));
      if (!isLive(record)) return null;
      if (!(await claim(keys.flowTaken(flowId), 1, secondsLeft(record.expiresAt)))) return null;
      await drop(keys.flow(flowId));
      const authentikCodeVerifier = record.authentikCodeVerifierSealed
        ? tryOpen(record.authentikCodeVerifierSealed)
        : null;
      // A sealed verifier that no longer opens leaves a flow its callback cannot finish.
      if (record.authentikCodeVerifierSealed && !authentikCodeVerifier) return null;
      return {
        codeChallenge: record.codeChallenge,
        appState: record.appState,
        ...(isNonEmptyString(record.nonce) ? { nonce: record.nonce } : {}),
        ...(isNonEmptyString(record.binderHash) ? { binderHash: record.binderHash } : {}),
        ...(authentikCodeVerifier ? { authentikCodeVerifier } : {}),
      };
    },

    // `authentikAccessToken` (optional) rides along sealed so the redemption can push the account
    // profile to Core as the user.
    async createCompletionCode({
      codeChallenge,
      identity,
      authentikRefreshToken,
      authentikAccessToken = null,
    }) {
      if (!isNonEmptyString(codeChallenge) || !isNonEmptyString(authentikRefreshToken)) {
        throw new TypeError('createCompletionCode needs codeChallenge and authentikRefreshToken');
      }
      const code = randomToken();
      const expiresAt = nowMs() + COMPLETION_CODE_TTL_SECONDS * 1000;
      await put(
        keys.code(code),
        {
          codeChallenge,
          identity: pickIdentity(identity),
          authentikRefreshTokenSealed: sealSecret(authentikRefreshToken, tokenKey),
          authentikAccessTokenSealed: isNonEmptyString(authentikAccessToken)
            ? sealSecret(authentikAccessToken, tokenKey)
            : null,
          expiresAt,
        },
        COMPLETION_CODE_TTL_SECONDS
      );
      return code;
    },

    async redeemCompletionCode(code, codeVerifier) {
      if (!isNonEmptyString(code)) return null;
      const record = await read(keys.code(code));
      if (!isLive(record)) return null;
      // Claim before checking the verifier: a wrong guess burns the code.
      if (!(await claim(keys.codeUsed(code), 1, secondsLeft(record.expiresAt)))) return null;
      await drop(keys.code(code));
      if (typeof codeVerifier !== 'string' || !VERIFIER_PATTERN.test(codeVerifier)) return null;
      if (!safeEqual(pkceS256(codeVerifier), record.codeChallenge)) return null;
      const authentikRefreshToken = tryOpen(record.authentikRefreshTokenSealed);
      if (!authentikRefreshToken) return null;
      const authentikAccessToken = record.authentikAccessTokenSealed
        ? tryOpen(record.authentikAccessTokenSealed)
        : null;
      return {
        identity: record.identity,
        authentikRefreshToken,
        ...(authentikAccessToken ? { authentikAccessToken } : {}),
      };
    },

    async issueTokens(identity, authentikRefreshToken, familyId) {
      if (!isNonEmptyString(authentikRefreshToken)) {
        throw new TypeError('issueTokens needs the Authentik refresh token');
      }
      const picked = pickIdentity(identity);
      let family = familyId;
      if (family === undefined || family === null) {
        family = randomToken();
      } else if (typeof family !== 'string' || !TOKEN_PATTERN.test(family)) {
        throw new TypeError('issueTokens got a malformed familyId');
      } else if (!(await readFamily(family))) {
        throw new SiloTokenStoreError('family_revoked');
      }

      const accessToken = randomToken();
      const refreshToken = randomToken();
      const issuedAt = nowMs();
      await put(
        keys.family(family),
        {
          identity: picked,
          authentikRefreshTokenSealed: sealSecret(authentikRefreshToken, tokenKey),
          revoked: false,
        },
        FAMILY_TTL_SECONDS
      );
      await put(
        keys.refresh(refreshToken),
        { familyId: family, expiresAt: issuedAt + REFRESH_TOKEN_TTL_SECONDS * 1000 },
        REFRESH_TOKEN_TTL_SECONDS
      );
      await put(
        keys.access(accessToken),
        { familyId: family, expiresAt: issuedAt + ACCESS_TOKEN_TTL_SECONDS * 1000 },
        ACCESS_TOKEN_TTL_SECONDS
      );
      return { accessToken, refreshToken, expiresIn: ACCESS_TOKEN_TTL_SECONDS };
    },

    async verifyAccessToken(accessToken) {
      if (!isNonEmptyString(accessToken)) return null;
      const record = await read(keys.access(accessToken));
      if (!isLive(record)) return null;
      const family = await readFamily(record.familyId);
      return family ? family.identity : null;
    },

    async useRefreshToken(refreshToken) {
      if (!isNonEmptyString(refreshToken)) return null;
      const record = await read(keys.refresh(refreshToken));
      if (!record) {
        // Already used: the tombstone names the family, and a replay is a theft signal.
        const tombstone = await read(keys.refreshUsed(refreshToken));
        if (tombstone?.familyId) await revokeFamily(tombstone.familyId);
        return null;
      }
      if (!isLive(record)) return null;
      // The family is read before the token is spent, so a store outage here (503) leaves the
      // refresh token usable for the app's retry.
      const family = await readFamily(record.familyId);
      if (!family) return null;
      // The claim key is the tombstone; it lives as long as the refresh token would have.
      const claimed = await claim(
        keys.refreshUsed(refreshToken),
        { familyId: record.familyId },
        secondsLeft(record.expiresAt)
      );
      if (!claimed) {
        // Lost the race against another use of the same token: a replay too.
        await revokeFamily(record.familyId);
        return null;
      }
      await drop(keys.refresh(refreshToken));
      const authentikRefreshToken = tryOpen(family.authentikRefreshTokenSealed);
      if (!authentikRefreshToken) {
        // Nothing in this family can be re-checked with Authentik any more.
        await revokeFamily(record.familyId);
        return null;
      }
      return { identity: family.identity, authentikRefreshToken, familyId: record.familyId };
    },

    /** Revokes the family of a live access token (logout). True when there was one to revoke. */
    async revokeAccessTokenFamily(accessToken) {
      if (!isNonEmptyString(accessToken)) return false;
      const record = await read(keys.access(accessToken));
      if (!isLive(record) || !(await readFamily(record.familyId))) return false;
      await revokeFamily(record.familyId);
      return true;
    },

    /**
     * A Silo client app's sign-in: a new client family (or, with `familyId`, a rotation inside a
     * live one) holding the account and the sealed app password, and a fresh token pair.
     */
    async issueClientTokens(account, credential, familyId) {
      const picked = pickAccount(account);
      const sealed = sealSecret(JSON.stringify(pickCredential(credential)), tokenKey);
      let family = familyId;
      let createdAt = nowMs();
      if (family === undefined || family === null) {
        family = randomToken();
      } else if (typeof family !== 'string' || !TOKEN_PATTERN.test(family)) {
        throw new TypeError('issueClientTokens got a malformed familyId');
      } else {
        const existing = await readClientFamily(family);
        if (!existing) throw new SiloTokenStoreError('family_revoked');
        createdAt = Number(existing.createdAt) || createdAt;
      }
      const accessToken = `${CLIENT_TOKEN_PREFIX}${randomToken()}`;
      const refreshToken = `${CLIENT_TOKEN_PREFIX}${randomToken()}`;
      const issuedAt = nowMs();
      await put(
        keys.family(family),
        { kind: 'client', account: picked, credentialSealed: sealed, createdAt, revoked: false },
        FAMILY_TTL_SECONDS
      );
      await put(
        keys.refresh(refreshToken),
        { familyId: family, expiresAt: issuedAt + REFRESH_TOKEN_TTL_SECONDS * 1000 },
        REFRESH_TOKEN_TTL_SECONDS
      );
      await put(
        keys.access(accessToken),
        { familyId: family, expiresAt: issuedAt + ACCESS_TOKEN_TTL_SECONDS * 1000 },
        ACCESS_TOKEN_TTL_SECONDS
      );
      return { accessToken, refreshToken, expiresIn: ACCESS_TOKEN_TTL_SECONDS, familyId: family };
    },

    /** `{account, credential, familyId, createdAt}` for a live client access token, else null. */
    async verifyClientAccessToken(accessToken) {
      if (typeof accessToken !== 'string' || !CLIENT_TOKEN_PATTERN.test(accessToken)) return null;
      const record = await read(keys.access(accessToken));
      if (!isLive(record)) return null;
      const family = await readClientFamily(record.familyId);
      if (!family) return null;
      const credential = openCredential(family.credentialSealed);
      if (!credential) return null;
      return {
        account: family.account,
        credential,
        familyId: record.familyId,
        createdAt: Number(family.createdAt) || 0,
      };
    },

    /**
     * Spends a client refresh token: `{account, credential, familyId}`, or null. A token used
     * before revokes its family (a replay is a theft signal), as for admin tokens. `check(found)`,
     * when given, runs after the family is read and before the token is spent: it may throw (the
     * token stays usable for a retry) or return false (the family is revoked).
     */
    async useClientRefreshToken(refreshToken, check) {
      if (typeof refreshToken !== 'string' || !CLIENT_TOKEN_PATTERN.test(refreshToken)) return null;
      const record = await read(keys.refresh(refreshToken));
      if (!record) {
        const tombstone = await read(keys.refreshUsed(refreshToken));
        if (tombstone?.familyId) await revokeFamily(tombstone.familyId);
        return null;
      }
      if (!isLive(record)) return null;
      const family = await readClientFamily(record.familyId);
      if (!family) return null;
      const credential = openCredential(family.credentialSealed);
      if (!credential) {
        await revokeFamily(record.familyId);
        return null;
      }
      const found = { account: family.account, credential, familyId: record.familyId };
      if (typeof check === 'function' && !(await check(found))) {
        await revokeFamily(record.familyId);
        return null;
      }
      const claimed = await claim(
        keys.refreshUsed(refreshToken),
        { familyId: record.familyId },
        secondsLeft(record.expiresAt)
      );
      if (!claimed) {
        await revokeFamily(record.familyId);
        return null;
      }
      await drop(keys.refresh(refreshToken));
      return found;
    },

    /** Revokes the family of a live client access token (logout). True when there was one. */
    async revokeClientAccessTokenFamily(accessToken) {
      if (typeof accessToken !== 'string' || !CLIENT_TOKEN_PATTERN.test(accessToken)) return false;
      const record = await read(keys.access(accessToken));
      if (!isLive(record) || !(await readClientFamily(record.familyId))) return false;
      await revokeFamily(record.familyId);
      return true;
    },

    revokeFamily,
  };
}
