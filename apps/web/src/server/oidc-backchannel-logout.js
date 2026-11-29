import crypto from 'crypto';

/**
 * OIDC Back-Channel Logout (`POST /auth/backchannel-logout`).
 *
 * The identity provider calls this endpoint directly with a `logout_token` JWT. Before anything
 * happens the claims are checked (issuer, audience, fresh `iat`, `jti`, logout event, no nonce),
 * the signature must verify against the provider's JWKS (or the client secret for HS* tokens),
 * and the `jti` must not have been accepted before. Only then are sessions destroyed: every
 * browser session of the subject (`sub`), or, for a token that carries only `sid`, exactly the
 * browser sessions signed in under that provider session (recorded at sign-in from the ID token).
 *
 * Media player credentials live in Velvet Server, which revokes them when their owner
 * signs in without a Velvet role and stops them once the owner has not signed in for
 * VELVET_DEVICE_OWNER_REVALIDATE_DAYS. A user disabled at the identity provider may never sign in
 * again, so with VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT=true a verified logout token that names a
 * user (`sub`) is also relayed, as received, to Velvet Server (revokeDeviceCredentialsOnLogout,
 * with the protocol service token). Velvet Server verifies the token itself against the provider,
 * derives the account from its issuer and subject and accepts each jti once: the gateway cannot
 * name an account. A sid-only token names no user and is never relayed; with the setting off
 * nothing is relayed. If Velvet Server does not confirm, the logout answers 400 so the provider
 * retries.
 */
export const isDeviceCredentialRevocationOnLogoutEnabled = (env = process.env) =>
  env.VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT === 'true';

const BC_LOGOUT_EVENT = 'http://schemas.openid.net/event/backchannel-logout';
const CLOCK_SKEW_SECONDS = 60;
// Logout tokens older than this are refused, so remembering a jti for the same window (plus
// skew on both sides) is enough to reject every replay.
const MAX_TOKEN_AGE_SECONDS = 10 * 60;
const REPLAY_WINDOW_SECONDS = MAX_TOKEN_AGE_SECONDS + 2 * CLOCK_SKEW_SECONDS;
const REPLAY_KEY_PREFIX = 'velvet:oidc-logout-jti:';

const decodeSegment = (segment) => JSON.parse(Buffer.from(segment, 'base64url').toString('utf8'));

const nonEmptyString = (value) => (typeof value === 'string' && value.length > 0 ? value : null);

/**
 * `sub` and `sid` of the ID token returned by the token endpoint at sign-in (already validated
 * by the OIDC client). `sid` lets a later sid-only back-channel logout find the session.
 */
export function readIdTokenSessionClaims(idToken) {
  try {
    const parts = String(idToken ?? '').split('.');
    if (parts.length < 2) return { sub: null, sid: null };
    const payload = decodeSegment(parts[1]);
    return { sub: nonEmptyString(payload?.sub), sid: nonEmptyString(payload?.sid) };
  } catch {
    return { sub: null, sid: null };
  }
}

/**
 * Parse and check the logout token claims (not the signature).
 * Returns `{ ok: true, token }` or `{ ok: false, error, log? }`.
 */
export function parseLogoutToken(
  rawToken,
  { expectedIssuer, expectedAudience, now = Date.now } = {}
) {
  const parts = String(rawToken).split('.');
  if (parts.length !== 3) return { ok: false, error: 'Invalid logout_token format' };

  let header;
  let payload;
  try {
    header = decodeSegment(parts[0]);
    payload = decodeSegment(parts[1]);
  } catch (error) {
    return {
      ok: false,
      error: 'Invalid logout_token',
      log: ['Failed to parse logout_token:', error?.message || error],
    };
  }

  // Validate required claims per OIDC Back-Channel Logout spec
  if (
    !payload.iss ||
    !payload.aud ||
    !payload.iat ||
    !payload.jti ||
    typeof payload.jti !== 'string'
  ) {
    return { ok: false, error: 'logout_token missing required claims' };
  }
  if (!payload.sub && !payload.sid) {
    return { ok: false, error: 'logout_token must contain sub or sid' };
  }
  const nowSeconds = Math.floor(now() / 1000);
  if (
    !Number.isFinite(payload.iat) ||
    payload.iat - CLOCK_SKEW_SECONDS > nowSeconds ||
    payload.iat + MAX_TOKEN_AGE_SECONDS + CLOCK_SKEW_SECONDS < nowSeconds
  ) {
    return { ok: false, error: 'logout_token is not fresh' };
  }
  if (Number.isFinite(payload.exp) && payload.exp + CLOCK_SKEW_SECONDS < nowSeconds) {
    return { ok: false, error: 'logout_token has expired' };
  }
  if (expectedIssuer && payload.iss !== expectedIssuer) {
    return {
      ok: false,
      error: 'Invalid issuer',
      log: ['Backchannel logout: issuer mismatch', { expected: expectedIssuer, got: payload.iss }],
    };
  }
  if (expectedAudience) {
    const audiences = Array.isArray(payload.aud) ? payload.aud : [payload.aud];
    if (!audiences.includes(expectedAudience)) {
      return {
        ok: false,
        error: 'Invalid audience',
        log: ['Backchannel logout: audience mismatch'],
      };
    }
  }
  if (!payload.events || !payload.events[BC_LOGOUT_EVENT]) {
    return { ok: false, error: 'Missing backchannel logout event' };
  }
  if (payload.nonce) {
    return { ok: false, error: 'logout_token must not contain nonce' };
  }

  return {
    ok: true,
    token: {
      header,
      payload,
      signingInput: `${parts[0]}.${parts[1]}`,
      signature: Buffer.from(parts[2], 'base64url'),
    },
  };
}

const HMAC_ALGORITHMS = { HS256: 'sha256', HS384: 'sha384', HS512: 'sha512' };
const ASYMMETRIC_ALGORITHMS = {
  RS256: { hash: 'sha256' },
  RS384: { hash: 'sha384' },
  RS512: { hash: 'sha512' },
  PS256: { hash: 'sha256', pss: 32 },
  PS384: { hash: 'sha384', pss: 48 },
  PS512: { hash: 'sha512', pss: 64 },
  ES256: { hash: 'sha256', ecdsa: true },
  ES384: { hash: 'sha384', ecdsa: true },
  ES512: { hash: 'sha512', ecdsa: true },
  EdDSA: { hash: null },
};

const verifyWithJwk = (jwk, spec, signingInput, signature) => {
  try {
    const key = crypto.createPublicKey({ key: jwk, format: 'jwk' });
    const verifyKey = spec.pss
      ? { key, padding: crypto.constants.RSA_PKCS1_PSS_PADDING, saltLength: spec.pss }
      : spec.ecdsa
        ? { key, dsaEncoding: 'ieee-p1363' }
        : key;
    return crypto.verify(spec.hash, Buffer.from(signingInput), verifyKey, signature);
  } catch {
    return false;
  }
};

/** Cached JWKS fetch. `getJwksUri` is resolved lazily (OIDC discovery). */
export function createJwksLoader({
  getJwksUri,
  fetchImpl = globalThis.fetch,
  ttlMs = 10 * 60_000,
}) {
  let cached = null;
  let fetchedAt = 0;
  return async ({ force = false } = {}) => {
    if (!force && cached && Date.now() - fetchedAt < ttlMs) return cached;
    const uri = await getJwksUri();
    if (!uri) throw new Error('OIDC provider does not publish a jwks_uri');
    const response = await fetchImpl(uri, { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error(`JWKS request failed (${response.status})`);
    const body = await response.json();
    cached = Array.isArray(body?.keys) ? body.keys : [];
    fetchedAt = Date.now();
    return cached;
  };
}

/**
 * Verify a parsed logout token's signature. Supports HS* with the OIDC client secret
 * (Authentik's default when a provider has no signing key) and RS/PS/ES/EdDSA via JWKS.
 * `alg: none` and unknown algorithms never verify.
 */
export function createLogoutTokenVerifier({ clientSecret, loadJwks }) {
  return async ({ header, signingInput, signature }) => {
    const alg = header?.alg;
    if (HMAC_ALGORITHMS[alg]) {
      if (!clientSecret) return false;
      const expected = crypto
        .createHmac(HMAC_ALGORITHMS[alg], clientSecret)
        .update(signingInput)
        .digest();
      return expected.length === signature.length && crypto.timingSafeEqual(expected, signature);
    }

    const spec = ASYMMETRIC_ALGORITHMS[alg];
    if (!spec || !loadJwks) return false;
    const candidatesFrom = (keys) =>
      keys.filter((jwk) => jwk.use !== 'enc' && (!header.kid || jwk.kid === header.kid));
    let candidates = candidatesFrom(await loadJwks());
    if (candidates.length === 0 && header.kid) {
      // Unknown key id: the provider may have rotated keys since the last fetch.
      candidates = candidatesFrom(await loadJwks({ force: true }));
    }
    return candidates.some((jwk) => verifyWithJwk(jwk, spec, signingInput, signature));
  };
}

/**
 * Remembers accepted logout-token `jti` values for the replay window. With a connected key-value
 * store (Valkey) the claim is one atomic `SET key owner NX EX ttl`, so of concurrent deliveries
 * of one token to any number of gateway instances exactly one wins; a bounded in-memory LRU also
 * catches replays within this instance. A release deletes the stored claim only if this guard's
 * claim still owns it (compare-and-delete), so a late release never frees another instance's
 * claim. Only a hash of the jti is stored. A connected store that fails the claim refuses it: the
 * provider retries.
 */
export function createLogoutReplayGuard({
  store = null,
  ttlSeconds = REPLAY_WINDOW_SECONDS,
  maxEntries = 10_000,
  now = Date.now,
} = {}) {
  const seen = new Map();
  const owned = new Map();
  const keyFor = (jti) =>
    `${REPLAY_KEY_PREFIX}${crypto.createHash('sha256').update(String(jti)).digest('hex')}`;

  return {
    /** True when the jti is new (and is now claimed); false for a replay or a failed claim. */
    async claim(jti) {
      const key = keyFor(jti);
      const expiresAt = seen.get(key);
      if (expiresAt && expiresAt > now()) return false;

      // Remember it synchronously so concurrent deliveries in this instance cannot both pass.
      seen.delete(key);
      seen.set(key, now() + ttlSeconds * 1000);
      while (seen.size > maxEntries) seen.delete(seen.keys().next().value);

      if (store?.isConnected) {
        const owner = crypto.randomUUID();
        let claimed;
        try {
          claimed = await store.setIfAbsent(key, owner, ttlSeconds);
        } catch {
          // The shared store failed: refuse the claim, and drop the local reservation so the
          // provider's retry reaches the store again instead of looking like a replay here.
          seen.delete(key);
          return false;
        }
        // Genuinely claimed elsewhere: keep the local reservation, it is a replay.
        if (!claimed) return false;
        owned.set(key, owner);
        while (owned.size > maxEntries) owned.delete(owned.keys().next().value);
      }
      return true;
    },

    /** Forget a claimed jti so the provider can retry a logout that failed after the claim. */
    async release(jti) {
      const key = keyFor(jti);
      seen.delete(key);
      const owner = owned.get(key);
      owned.delete(key);
      if (owner && store?.isConnected) await store.deleteIfEquals(key, owner);
    },

    get size() {
      return seen.size;
    },
  };
}

export function createBackchannelLogoutHandler({
  authDisabled = false,
  expectedIssuer,
  expectedAudience,
  getSessionStore,
  revokeDeviceCredentialsOnLogout = false,
  relayLogoutToken,
  verifyLogoutToken,
  replayGuard = createLogoutReplayGuard(),
  logger,
}) {
  return async (req, res) => {
    // OIDC Back-Channel Logout 1.0 section 2.8: responses should not be cached.
    res.set('Cache-Control', 'no-store');
    if (authDisabled) {
      return res.sendStatus(200);
    }

    try {
      // Require logout_token (OIDC Back-Channel Logout spec)
      if (!req.body?.logout_token) {
        return res.status(400).json({ error: 'Missing logout_token' });
      }

      const parsed = parseLogoutToken(req.body.logout_token, { expectedIssuer, expectedAudience });
      if (!parsed.ok) {
        if (parsed.log) logger.error(...parsed.log);
        return res.status(400).json({ error: parsed.error });
      }

      const userId = nonEmptyString(parsed.token.payload.sub);
      const oidcSid = nonEmptyString(parsed.token.payload.sid);
      if (!userId && !oidcSid) {
        logger.error('Backchannel logout: No user or session identifier found in token');
        return res.status(400).json({ error: 'Missing user identifier in token' });
      }

      let verified = false;
      try {
        verified = Boolean(await verifyLogoutToken?.(parsed.token));
      } catch (error) {
        logger.error('Backchannel logout: signature verification failed:', error.message);
      }
      if (!verified) {
        logger.error('Backchannel logout: logout_token signature not verified; nothing changed');
        return res.status(400).json({ error: 'Invalid logout_token signature' });
      }

      // After the signature check, so forged tokens cannot burn a legitimate jti.
      const { jti } = parsed.token.payload;
      if (!(await replayGuard.claim(jti))) {
        logger.error('Backchannel logout: replayed logout_token rejected');
        return res.status(400).json({ error: 'logout_token has already been used' });
      }

      // A failed logout answers 400 (the spec's status for "the logout failed"). The jti is
      // released first so the provider's retry of the same token is not rejected as a replay.
      const failLogout = async (error) => {
        try {
          await replayGuard.release?.(jti);
        } catch (releaseError) {
          logger.error(
            'Backchannel logout: could not release logout_token jti:',
            releaseError.message
          );
        }
        return res.status(400).json({ error });
      };

      // The OIDC provider calls this endpoint directly (not through the user's browser),
      // so req.session won't match the target user — we must query the session store.
      // With a subject, every session of that user ends; with only sid, exactly the sessions
      // signed in under that provider session.
      try {
        const sessionStore = getSessionStore?.();
        const destroy = userId ? sessionStore?.destroyByUserId : sessionStore?.destroyByOidcSid;
        if (destroy) {
          await destroy.call(sessionStore, userId ?? oidcSid);
        } else {
          logger.error(
            '⚠️ Session store cannot destroy sessions by user or provider session — backchannel logout may be incomplete'
          );
        }
      } catch (sessionErr) {
        logger.error('❌ Backchannel logout could not destroy sessions:', sessionErr.message);
        return failLogout('Session logout failed');
      }

      if (revokeDeviceCredentialsOnLogout && userId) {
        try {
          const revoked = await relayLogoutToken(String(req.body.logout_token));
          logger.info?.('Backchannel logout revoked media player credentials', { count: revoked });
        } catch (error) {
          logger.error(
            '❌ Backchannel logout could not revoke media player credentials:',
            error.message
          );
          return failLogout('Media player credential revocation failed');
        }
      }

      return res.sendStatus(200);
    } catch (error) {
      logger.error('❌ Backchannel logout error:', error.message);
      return res.sendStatus(500);
    }
  };
}
