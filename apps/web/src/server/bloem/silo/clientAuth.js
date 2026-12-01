import { createHash } from 'node:crypto';

import express from 'express';

import {
  DeviceCredentialUnusableError,
  DeviceCredentialsThrottledError,
  DeviceCredentialsUnavailableError,
} from '../../core-device-credentials.js';
import { SERVER_NAME } from './authRoutes.js';
import { CoreUnavailableError } from './core.js';
import {
  DEVICE_FLOW_TTL_SECONDS,
  DEVICE_POLL_INTERVAL_SECONDS,
  createDeviceFlowStore,
} from './deviceFlow.js';
import { problemBody, sendProblem } from './problem.js';
import { CLIENT_TOKEN_PATTERN, SiloTokenStoreError } from './tokenStore.js';
import { CoreRequestError } from './userCore.js';
import { capabilityDocument } from './wire.js';

// Bloem: the Silo client apps' sign-in (step 1 of docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md):
// discovery (system/info, system/setup, branding, /health), password login with a Velvet app password (a device
// credential), device-code sign-in (start, poll, capability; the approval page is activate.js), refresh, logout,
// account, profiles, libraries. Wire shapes: docs/bloem/silo-client-api-survey.md.
//
// `registerClientAuthRoutes(router, deps)` registers the routes and returns `requireSiloUser`: middleware that
// accepts a client access token and sets `req.siloUser = { identity, credential, profileId, core }` (core =
// deps.userCore.forCredential(...), Core calls as the user) or answers 401 problem+json.
//
// Client tokens are the façade's own opaque tokens (tokenStore.js issueClientTokens: 1 h access, 30 d rotating
// refresh, the app password sealed in the family). They start with `vsc_`, so `/api/v2/auth/refresh` and
// `/logout`, which the admin sign-in (authRoutes.js) also serves, are answered here for client tokens and passed
// on (next) for every other token; router.js registers these routes first.
//
// The Bloem Admin apps' OAuth tokens are refused on the user routes (401): their families hold an Authentik
// session, not a Velvet app password, so there is no credential to call Core as the user with.
//
// Every answer here is problem+json on error (problem.js). Tokens, codes, passwords, emails and addresses never
// reach a log.

// Silo's profile for a Velvet account: one, id "1", no PIN.
export const PROFILE_ID = '1';
export const LOGIN_SUBTITLE = 'Sign in with an app password from Velvet: Settings, Devices.';
const MAX_FIELD_LENGTH = 512;
const MAX_DEVICE_NAME = 128;
const MAX_DEVICE_PLATFORM = 64;
const LIBRARY_PAGE_LIMIT = 100;
const LIBRARY_MAX_PAGES = 10;
// The app password's protocol toward Core: a general credential, as the Jellyfin adapter presents it
// (userCore.js uses the same).
const CREDENTIAL_PROTOCOL = 'jellyfin';

const DEVICE_CAPABILITY = capabilityDocument({
  state: 'available',
  remote_playback_handoff: false,
  protocol_versions: [2],
});

const isNonEmptyString = (value) => typeof value === 'string' && value !== '';

const noStore = (res) => {
  res.set('Cache-Control', 'no-store');
  res.set('Referrer-Policy', 'no-referrer');
};

/** The client access token of a request (`vsc_…`), or null. */
export const clientBearer = (req) => {
  const match = /^Bearer\s+(\S+)$/i.exec(String(req.headers.authorization ?? '').trim());
  return match && CLIENT_TOKEN_PATTERN.test(match[1]) ? match[1] : null;
};

/** Silo's Account for a client family's account. Velvet's app users are never Silo admins (see README). */
export const accountView = (account) => ({
  id: account.accountDigest,
  username: account.username ?? account.displayName ?? 'Velvet',
  email: account.email ?? '',
  role: 'user',
  permissions: [],
  download_allowed: false,
});

/** Silo's TokenPair. */
export const tokenPair = (issued, account) => ({
  access_token: issued.accessToken,
  refresh_token: issued.refreshToken,
  expires_in: issued.expiresIn,
  user: accountView(account),
});

const instant = (ms) => new Date(Number(ms) > 0 ? Number(ms) : Date.UTC(2026, 0, 1)).toISOString();

/** The one profile: every member Apple's APIv2Profile decodes, strings '' rather than null. */
export const profileView = (account, createdAtMs) => ({
  id: PROFILE_ID,
  name: account.displayName ?? account.username ?? 'Velvet',
  avatar: '',
  avatar_source: 'none',
  has_pin: false,
  is_child: false,
  is_primary: true,
  max_content_rating: '',
  quality_preference: 'auto',
  language: '',
  preferred_metadata_language: '',
  subtitle_language: '',
  subtitle_mode: 'auto',
  auto_skip_intro: false,
  auto_skip_credits: false,
  auto_skip_recap: false,
  auto_play_next_preview: false,
  show_forced_subtitles: false,
  library_restrictions_enabled: false,
  allowed_library_ids: [],
  max_playback_quality: '',
  created_at: instant(createdAtMs),
  updated_at: instant(createdAtMs),
});

const reasonOf = (error) => error?.code || error?.name || 'error';

/**
 * Registers the client sign-in routes; returns `requireSiloUser`. Deps (router.js clientDeps): tokens, store,
 * userCore, deviceCredentials, ids, libraries, rateLimiter, logger, publicUrl, serverId, version, tokenKey, now.
 */
export function registerClientAuthRoutes(router, deps) {
  const {
    tokens,
    store,
    userCore,
    deviceCredentials,
    ids,
    libraries = {},
    rateLimiter = (req, res, next) => next(),
    logger,
    publicUrl,
    serverId,
    version = 'unknown',
    tokenKey,
    now = Date.now,
  } = deps;
  const publicBase = String(publicUrl).replace(/\/+$/, '');
  const publicOrigin = new URL(publicBase).origin;
  const flows = createDeviceFlowStore({ store, tokenKey, now });
  const movieLibraries = new Set(libraries.movieLibraryIds ?? []);
  const contractDigest = createHash('sha256')
    .update(`velvet-silo-client-api\0${version}`)
    .digest('hex');

  const log = (level, message, fields) => {
    try {
      logger?.[level]?.(message, fields);
    } catch {
      // Logging never changes an answer.
    }
  };

  // JSON bodies. A malformed or oversized one is a problem answer that also carries the admin
  // apps' `error` member: /api/v2/auth/refresh parses here before the token kind is known.
  const parseJson = express.json({ limit: '16kb' });
  const badBody = (res, status, code, detail) => {
    res.status(status).type('application/problem+json');
    res.set('Cache-Control', 'no-store');
    return res.send(JSON.stringify({ ...problemBody(status, code, detail), error: code }));
  };
  const jsonBody = (req, res, next) =>
    parseJson(req, res, (error) => {
      if (!error) return next();
      if (error.status === 413) return badBody(res, 413, 'payload_too_large');
      return badBody(res, 400, 'invalid_request', 'The request body is not valid JSON.');
    });
  const bodyOf = (req) =>
    req.body && typeof req.body === 'object' && !Array.isArray(req.body) ? req.body : {};

  /** Maps a failure to Silo's problem answer. */
  const fail = (res, error) => {
    if (res.headersSent) return undefined;
    if (error instanceof SiloTokenStoreError) {
      if (error.code === 'family_revoked') return sendProblem(res, 401, 'session_expired');
      log('error', 'Silo client sign-in: the token store (Valkey) failed', { reason: error.code });
      return sendProblem(res, 503, 'service_unavailable');
    }
    if (error instanceof DeviceCredentialsThrottledError) {
      res.set('Retry-After', String(error.retryAfterSeconds));
      return sendProblem(res, 429, 'rate_limited', 'Too many sign-in attempts; try again later.');
    }
    if (error instanceof DeviceCredentialsUnavailableError) {
      log('error', 'Silo client sign-in: app passwords cannot be checked (Velvet Core)', {});
      res.set('Retry-After', '30');
      return sendProblem(res, 503, 'service_unavailable');
    }
    if (error instanceof CoreUnavailableError) {
      log('error', 'Silo client: Velvet Core did not answer', {
        operation: error.operation,
        ...(error.status ? { status: error.status } : {}),
        ...(error.reason ? { reason: error.reason } : {}),
      });
      return sendProblem(res, 503, 'service_unavailable');
    }
    if (error instanceof CoreRequestError) {
      if (error.status === 401) return sendProblem(res, 401, 'unauthenticated');
      if (error.status === 403) return sendProblem(res, 403, 'forbidden');
      if (error.status === 404) return sendProblem(res, 404, 'not_found');
      log('error', 'Silo client: Velvet Core refused a request', {
        status: error.status,
        reason: error.code,
      });
      return sendProblem(res, 502, 'bad_gateway');
    }
    log('error', 'Silo client request failed', { reason: reasonOf(error) });
    return sendProblem(res, 500, 'internal_error');
  };

  /** The app password check with Core: account info, or null when Core refuses the credential. */
  const checkCredential = async (credential, req) => {
    if (!deviceCredentials || typeof deviceCredentials.validateUsernameCode !== 'function') {
      throw new DeviceCredentialsUnavailableError();
    }
    try {
      return await deviceCredentials.validateUsernameCode(credential.username, credential.code, {
        protocol: CREDENTIAL_PROTOCOL,
        source: req.ip,
      });
    } catch (error) {
      if (error instanceof DeviceCredentialUnusableError) return null;
      throw error;
    }
  };

  /** The request's origin when it is Velvet's public origin (Roku's request_origin), else null. */
  const requestOrigin = (req) => {
    try {
      const origin = new URL(`${req.protocol}://${req.host}`).origin;
      return origin === publicOrigin ? origin : null;
    } catch {
      return null;
    }
  };

  // ---- Discovery (public) ----

  router.get('/health', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({ status: 'ok', server_name: SERVER_NAME, server_id: serverId });
  });

  router.get('/api/v2/system/info', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    const origin = requestOrigin(req);
    res.json({
      server_version: version,
      api_major: 2,
      contract_digest: contractDigest,
      links: {
        openapi: '/api/v2/openapi.json',
        capabilities: '/api/v2/capabilities',
        identity: '/api/v2/system/identity',
      },
      ...(origin ? { request_origin: origin } : {}),
    });
  });

  router.get('/api/v2/system/setup', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({ needs_setup: false, wizard_completed: true });
  });

  router.get('/api/v2/theme/branding', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({
      server_name: SERVER_NAME,
      login_subtitle: LOGIN_SUBTITLE,
      storage_available: false,
    });
  });

  // ---- Password sign-in: a Velvet app password ----

  router.post('/api/v2/auth/login', rateLimiter, jsonBody, async (req, res) => {
    noStore(res);
    const { username, password } = bodyOf(req);
    if (
      !isNonEmptyString(username) ||
      !isNonEmptyString(password) ||
      username.length > MAX_FIELD_LENGTH ||
      password.length > MAX_FIELD_LENGTH
    ) {
      return sendProblem(
        res,
        422,
        'validation_failed',
        'A username and an app password are required.'
      );
    }
    const credential = { username: username.trim(), code: password.trim() };
    try {
      const info = await checkCredential(credential, req);
      if (!info || typeof info.accountId !== 'string') {
        return sendProblem(
          res,
          401,
          'invalid_token',
          'The username or app password is not valid. Make an app password in Velvet under Settings, Devices.'
        );
      }
      const account = { accountDigest: info.accountId, username: credential.username };
      const issued = await tokens.issueClientTokens(account, credential);
      return res.json(tokenPair(issued, account));
    } catch (error) {
      return fail(res, error);
    }
  });

  // ---- Refresh and logout for client tokens (admin tokens go on to authRoutes.js) ----

  router.post('/api/v2/auth/refresh', rateLimiter, jsonBody, async (req, res, next) => {
    const refreshToken = bodyOf(req).refresh_token;
    if (typeof refreshToken !== 'string' || !CLIENT_TOKEN_PATTERN.test(refreshToken)) return next();
    noStore(res);
    try {
      // The app password is re-checked before the refresh token is spent: an outage (503) or a
      // throttle (429) leaves it usable for the retry; a revoked app password ends the family.
      const used = await tokens.useClientRefreshToken(refreshToken, async (found) =>
        Boolean(await checkCredential(found.credential, req))
      );
      if (!used) return sendProblem(res, 401, 'session_expired');
      const issued = await tokens.issueClientTokens(used.account, used.credential, used.familyId);
      return res.json({
        access_token: issued.accessToken,
        refresh_token: issued.refreshToken,
        expires_in: issued.expiresIn,
      });
    } catch (error) {
      return fail(res, error);
    }
  });

  router.post('/api/v2/auth/logout', rateLimiter, async (req, res, next) => {
    const token = clientBearer(req);
    if (!token) return next();
    noStore(res);
    try {
      if (!(await tokens.revokeClientAccessTokenFamily(token))) {
        return sendProblem(res, 401, 'unauthenticated');
      }
      return res.status(204).end();
    } catch (error) {
      return fail(res, error);
    }
  });

  // ---- The signed-in user ----

  const requireSiloUser = async (req, res, next) => {
    const token = clientBearer(req);
    if (!token) return sendProblem(res, 401, 'unauthenticated');
    let found;
    try {
      found = await tokens.verifyClientAccessToken(token);
    } catch (error) {
      return fail(res, error);
    }
    if (!found) return sendProblem(res, 401, 'unauthenticated');
    req.siloUser = {
      identity: found.account,
      credential: found.credential,
      familyId: found.familyId,
      createdAt: found.createdAt,
      // One profile per account; Apple's "" (no profile chosen yet) is none, which is the same one.
      profileId: PROFILE_ID,
      core: userCore.forCredential(found.credential, { source: req.ip }),
    };
    return next();
  };

  router.get('/api/v2/account/me', rateLimiter, requireSiloUser, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json(accountView(req.siloUser.identity));
  });

  router.get('/api/v2/profiles', rateLimiter, requireSiloUser, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({
      items: [profileView(req.siloUser.identity, req.siloUser.createdAt)],
      avatar_upload_enabled: false,
    });
  });

  router.post(
    '/api/v2/profiles/:id/verify-pin',
    rateLimiter,
    requireSiloUser,
    jsonBody,
    (req, res) => {
      res.set('Cache-Control', 'no-store');
      if (req.params.id !== PROFILE_ID)
        return sendProblem(res, 404, 'not_found', 'Profile not found.');
      // The profile has no PIN: any PIN opens it, with no profile token to carry.
      return res.json({ valid: true, expires_at: null });
    }
  );

  router.get('/api/v2/user/libraries', rateLimiter, requireSiloUser, async (req, res) => {
    res.set('Cache-Control', 'no-store');
    try {
      const rows = [];
      let cursor;
      for (let page = 0; page < LIBRARY_MAX_PAGES; page += 1) {
        const body = await req.siloUser.core.send('GET', '/api/v1/libraries', {
          query: { limit: LIBRARY_PAGE_LIMIT, cursor },
        });
        for (const item of Array.isArray(body?.items) ? body.items : []) {
          if (isNonEmptyString(item?.id)) rows.push(item);
        }
        cursor = isNonEmptyString(body?.nextCursor) ? body.nextCursor : undefined;
        if (!cursor) break;
      }
      const seen = new Set();
      const items = [];
      for (const row of rows) {
        if (seen.has(row.id)) continue;
        seen.add(row.id);
        let id;
        try {
          id = await ids.toDecimal('library', row.id);
        } catch {
          throw new SiloTokenStoreError('id_map_failed');
        }
        items.push({
          id,
          name: typeof row.name === 'string' && row.name.trim() ? row.name.trim() : 'Library',
          type: movieLibraries.has(row.id) ? 'movies' : 'series',
          sort_order: items.length,
        });
      }
      return res.json({ items });
    } catch (error) {
      return fail(res, error);
    }
  });

  // ---- Device-code sign-in (approved on /activate, activate.js) ----

  router.get('/api/v2/auth/device/capability', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json(DEVICE_CAPABILITY);
  });

  router.post('/api/v2/auth/device/start', rateLimiter, jsonBody, async (req, res) => {
    noStore(res);
    const body = bodyOf(req);
    const text = (value) => (typeof value === 'string' ? value.trim() : '');
    if (
      (body.device_name !== undefined && typeof body.device_name !== 'string') ||
      (body.device_platform !== undefined && typeof body.device_platform !== 'string') ||
      text(body.device_name).length > MAX_DEVICE_NAME ||
      text(body.device_platform).length > MAX_DEVICE_PLATFORM
    ) {
      return sendProblem(
        res,
        422,
        'validation_failed',
        'device_name or device_platform is not valid.'
      );
    }
    const purpose = text(body.client_purpose) || 'device_login';
    // Remote playback handoff (a temporary session for another person's profile) is not offered
    // (capability remote_playback_handoff: false).
    if (purpose !== 'device_login' || body.temporary === true) {
      return sendProblem(
        res,
        422,
        'validation_failed',
        'Only device_login is supported by this server.'
      );
    }
    const devicePlatform = text(body.device_platform);
    const deviceName = text(body.device_name) || devicePlatform || 'Silo app';
    try {
      const started = await flows.start({ deviceName, devicePlatform, clientPurpose: purpose });
      const verificationUri = `${publicBase}/activate`;
      return res.status(201).json({
        device_code: started.deviceCode,
        user_code: started.userCode,
        match_code: started.matchCode,
        verification_uri: verificationUri,
        verification_uri_complete: `${verificationUri}?code=${encodeURIComponent(started.userCode)}`,
        expires_at: new Date(started.expiresAt).toISOString(),
        expires_in: DEVICE_FLOW_TTL_SECONDS,
        interval: DEVICE_POLL_INTERVAL_SECONDS,
        device_name: deviceName,
        device_platform: devicePlatform,
        client_purpose: purpose,
        temporary: false,
      });
    } catch (error) {
      return fail(res, error);
    }
  });

  router.post('/api/v2/auth/device/poll', rateLimiter, jsonBody, async (req, res) => {
    noStore(res);
    const deviceCode = bodyOf(req).device_code;
    if (!isNonEmptyString(deviceCode) || deviceCode.length > MAX_FIELD_LENGTH) {
      return sendProblem(res, 422, 'validation_failed', 'device_code is required.');
    }
    try {
      const polled = await flows.poll(deviceCode);
      if (!polled) return sendProblem(res, 404, 'not_found', 'Device login request not found.');
      const answer = {
        status: polled.status,
        poll_after: DEVICE_POLL_INTERVAL_SECONDS,
        profile_id: '',
        profile_token: '',
        temporary: false,
      };
      if (polled.status === 'approved') {
        const issued = await tokens.issueClientTokens(polled.account, polled.credential);
        answer.tokens = tokenPair(issued, polled.account);
      }
      return res.json(answer);
    } catch (error) {
      return fail(res, error);
    }
  });

  return requireSiloUser;
}
