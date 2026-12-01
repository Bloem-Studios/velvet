import { readFileSync } from 'node:fs';

import { Router } from 'express';

import { CoreUnavailableError, createCoreClient } from './core.js';
import { assertKey } from './crypto.js';
import {
  SERVER_NAME,
  createRequireSiloAdmin,
  registerAuthRoutes,
  sendError,
} from './authRoutes.js';
import { registerHistoryRoutes } from './history.js';
import { createPosterUrl, registerImageRoute, registerPosterRoute } from './posters.js';
import { registerSessionRoutes } from './sessions.js';
import { SiloTokenStoreError, createSiloTokenStore } from './tokenStore.js';
import { registerCatalogRoutes } from './catalog.js';
import { createActivatePages } from './activate.js';
import { registerClientAuthRoutes } from './clientAuth.js';
import { createIdMap } from './ids.js';
import { registerPlaybackRoutes } from './playback.js';
import { problemBody } from './problem.js';
import { CoreRequestError, createUserCoreClient } from './userCore.js';

// Bloem: the Silo admin façade, so the Bloem Admin apps can add Velvet as a server. One router,
// mounted by server.js ahead of Velvet's API routing, for exactly:
// - GET /api/v1/health, for app clients only: a request carrying Velvet-API-Version,
//   Velvet-Device-Class (the web SDK) or the web session cookie stays Velvet's (Core's component
//   health behind the browser gateway).
// - /api/v2/*: Silo's paths; anything the façade does not serve is 404 {"error":"not_found"}.
//   Admin sessions and playback history read (and stop) Velvet's play log through Core
//   (sessions.js, history.js, core.js).
// - /api/bloem/silo/*: the façade's Authentik callback and the signed, unauthenticated poster
//   links on session cards (posters.js).
// - GET /health (Silo Android's reachability check; Velvet serves nothing there) and the Silo
//   client apps' sign-in (clientAuth.js). `router.activatePages` is the device-code approval page
//   (/activate, activate.js), which server.js mounts after the browser session middleware.
// Without BLOEM_SILO_TOKEN_KEY, BLOEM_SILO_POSTER_KEY (both 32 bytes, base64) and
// BLOEM_SILO_SERVER_ID (a UUID), or without OIDC and PUBLIC_URL, the façade is off: /api/v2/* and
// /api/bloem/silo/* answer 404 and /api/v1/health stays Velvet's.

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const OIDC_FUNCTIONS = [
  'discovery',
  'buildAuthorizationUrl',
  'authorizationCodeGrant',
  'refreshTokenGrant',
  'fetchUserInfo',
  'randomNonce',
];

// Authentik's discovery document is reused this long; a failed discovery is never kept.
export const DISCOVERY_TTL_MS = 60 * 60 * 1000;

const passThrough = (req, res, next) => next();

/**
 * Cached Authentik discovery (openid-client's Configuration), shared by start, callback and
 * refresh. Concurrent callers share one lookup; a rejected lookup is dropped so the next call
 * tries again.
 */
export function createCachedDiscovery(oidc, { now = Date.now, ttlMs = DISCOVERY_TTL_MS } = {}) {
  let cached = null;
  return () => {
    if (cached && now() - cached.at < ttlMs) return cached.promise;
    const entry = {
      at: now(),
      promise: Promise.resolve().then(() =>
        oidc.discovery(new URL(oidc.authority), oidc.clientId, oidc.clientSecret)
      ),
    };
    cached = entry;
    entry.promise.catch(() => {
      if (cached === entry) cached = null;
    });
    return entry.promise;
  };
}
// Silo's apps read a problem document (problem.js); the Bloem Admin apps read `error`, which it also carries.
const notFound = (req, res) => {
  res.status(404).type('application/problem+json');
  res.send(JSON.stringify({ ...problemBody(404, 'not_found'), error: 'not_found' }));
};

/** Velvet's version from a package.json, or 'unknown'. */
export function readPackageVersion(packageJsonPath) {
  try {
    const version = JSON.parse(readFileSync(packageJsonPath, 'utf8')).version;
    return typeof version === 'string' && version ? version : 'unknown';
  } catch {
    return 'unknown';
  }
}

const isHttpUrl = (value) => {
  try {
    return ['http:', 'https:'].includes(new URL(value).protocol);
  } catch {
    return false;
  }
};

/** Why the façade is off (setting names only, never values); empty when it can run. */
export function siloFacadeProblems({ env = {}, oidc, publicUrl }) {
  const problems = [];
  for (const name of ['BLOEM_SILO_TOKEN_KEY', 'BLOEM_SILO_POSTER_KEY']) {
    try {
      assertKey(env[name], name);
    } catch {
      problems.push(name);
    }
  }
  if (typeof env.BLOEM_SILO_SERVER_ID !== 'string' || !UUID.test(env.BLOEM_SILO_SERVER_ID.trim())) {
    problems.push('BLOEM_SILO_SERVER_ID');
  }
  if (!oidc || OIDC_FUNCTIONS.some((name) => typeof oidc[name] !== 'function') || !oidc.authority) {
    problems.push('OIDC');
  }
  if (!isHttpUrl(publicUrl)) problems.push('PUBLIC_URL');
  return problems;
}

const hasCookie = (header, name) =>
  Boolean(name) &&
  typeof header === 'string' &&
  header.split(';').some((part) => part.split('=', 1)[0].trim() === name);

/** True when GET /api/v1/health is Velvet's own request, not an app's. */
const isVelvetRequest = (req, sessionCookieName) =>
  req.headers['velvet-api-version'] !== undefined ||
  req.headers['velvet-device-class'] !== undefined ||
  hasCookie(req.headers.cookie, sessionCookieName);

const safeLog = (logger, level, message, fields) => {
  try {
    logger?.[level]?.(message, fields);
  } catch {
    // Logging never changes an answer.
  }
};

/**
 * Store and Core failures are 503 (the app shows the section error); a revoked family is 401.
 * A Core failure is logged by operation and status only.
 */
const errorHandler = (logger) => (error, req, res, next) => {
  if (res.headersSent) return next(error);
  if (error instanceof CoreUnavailableError) {
    // error, as upstream logs every 5xx: the gateway drops warn by default.
    safeLog(logger, 'error', 'Silo façade: Velvet Core did not answer', {
      operation: error.operation,
      ...(error.status ? { status: error.status } : {}),
      ...(error.reason ? { reason: error.reason } : {}),
    });
    return sendError(res, 503, 'service_unavailable');
  }
  if (error instanceof CoreRequestError) {
    // A Core refusal on a client route: Silo's problem shape with Core's status class.
    const status = error.status === 404 ? 404 : error.status === 403 ? 403 : error.status === 401 ? 401 : 400;
    res.status(status).type('application/problem+json');
    const code = status === 404 ? 'not_found' : status === 403 ? 'forbidden' : status === 401 ? 'unauthenticated' : 'invalid_request';
    return res.send(JSON.stringify({ ...problemBody(status, code), error: code }));
  }
  if (error instanceof SiloTokenStoreError) {
    if (error.code === 'family_revoked') return sendError(res, 401, 'session_expired');
    safeLog(logger, 'error', 'Silo façade: the token store (Valkey) failed', {
      reason: error.code,
    });
    return sendError(res, 503, 'service_unavailable');
  }
  if (error?.type === 'entity.parse.failed' || error?.status === 400) {
    return sendError(res, 400, 'invalid_request');
  }
  if (error?.status === 413) return sendError(res, 413, 'payload_too_large');
  safeLog(logger, 'error', 'Silo façade request failed', { reason: error?.name || 'error' });
  return sendError(res, 500, 'internal_error');
};

/**
 * The façade router. `store` is the gateway's redisClient (setIfAbsent is required), `oidc` the
 * gateway's openid-client object, `rateLimiter` its apiRateLimiter, `scope` the web sign-in's
 * configured OIDC scopes. `coreBaseUrl` and `fetchImpl` reach Core for the account-profile push;
 * `core` is the Core client holding the gateway's service token (core.js), for the admin sessions,
 * history and posters (without one they answer 503).
 */
export function createSiloFacadeRouter({
  env = process.env,
  store,
  oidc,
  logger,
  rateLimiter = passThrough,
  publicUrl,
  version = 'unknown',
  startedAt = Date.now(),
  coreBaseUrl,
  fetchImpl,
  sessionCookieName,
  scope,
  core = createCoreClient(),
  // Bloem Silo client apps (docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md): Core calls as the
  // signed-in user (userCore.js), the app-password check (core-device-credentials.js) and the library roles.
  userCore = createUserCoreClient(),
  deviceCredentials,
  libraries = { movieLibraryIds: [], vrLibraryIds: [] },
  // The browser session's OIDC access-token renewal (server.js), for the /activate page's Core call.
  refreshSessionAccessToken,
  now,
}) {
  const router = Router();
  const problems = siloFacadeProblems({ env, oidc, publicUrl });
  let tokens = null;
  if (problems.length === 0) {
    try {
      tokens = createSiloTokenStore({
        store,
        tokenKey: env.BLOEM_SILO_TOKEN_KEY,
        ...(now ? { now } : {}),
      });
    } catch {
      problems.push('store');
    }
  }
  if (problems.length > 0) {
    try {
      // A startup notice (always shown), naming settings only, never their values.
      const log = typeof logger?.notice === 'function' ? logger.notice : logger?.warn;
      log?.call(logger, 'Bloem Silo admin façade is off; /api/v2 answers 404', {
        missing: problems,
      });
    } catch {
      // Logging never changes an answer.
    }
    router.use(['/api/v2', '/api/bloem/silo'], rateLimiter, notFound);
    router.activatePages = passThrough;
    return router;
  }

  const serverId = env.BLOEM_SILO_SERVER_ID.trim().toLowerCase();
  const startedAtText = new Date(startedAt).toISOString();
  const requireSiloAdmin = createRequireSiloAdmin(tokens);

  router.get(
    '/api/v1/health',
    (req, res, next) => (isVelvetRequest(req, sessionCookieName) ? next('route') : next()),
    rateLimiter,
    (req, res) => {
      res.set('Cache-Control', 'no-store');
      res.json({ status: 'ok', server_name: SERVER_NAME, version });
    }
  );

  router.get('/api/v2/system/identity', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({ server_id: serverId, server_name: SERVER_NAME });
  });

  const clock = now ?? Date.now;
  const ids = createIdMap({ store });
  const clientDeps = {
    tokens,
    store,
    userCore,
    deviceCredentials,
    ids,
    libraries,
    rateLimiter,
    logger,
    publicUrl,
    serverId,
    version,
    posterKey: env.BLOEM_SILO_POSTER_KEY,
    tokenKey: env.BLOEM_SILO_TOKEN_KEY,
    sessionCookieName,
    now: clock,
  };
  // Before the admin sign-in: the client routes answer /api/v2/auth/refresh and /logout for client
  // tokens and pass every other token on to authRoutes.js.
  const requireSiloUser = registerClientAuthRoutes(router, clientDeps);
  // The device-code approval page, which needs the browser session: server.js mounts it later.
  router.activatePages = createActivatePages({
    store,
    tokenKey: env.BLOEM_SILO_TOKEN_KEY,
    coreBaseUrl,
    ...(fetchImpl ? { fetchImpl } : {}),
    rateLimiter,
    logger,
    now: clock,
    refreshSessionAccessToken,
    deviceCredentials,
  });

  registerAuthRoutes(router, {
    tokens,
    oidc,
    discover: createCachedDiscovery(oidc),
    logger,
    rateLimiter,
    publicUrl,
    serverId,
    coreBaseUrl,
    fetchImpl,
    scope,
    passwordLogin: deviceCredentials?.isAvailable?.() === true,
  });

  // getAdminServerStatus: the apps' administrator probe. Velvet has no restart state.
  router.get('/api/v2/admin/server/status', rateLimiter, requireSiloAdmin, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({
      started_at: startedAtText,
      restart_required: false,
      restart_requested: false,
      version,
    });
  });

  registerSessionRoutes(router, {
    core,
    requireSiloAdmin,
    rateLimiter,
    posterUrl: createPosterUrl({ posterKey: env.BLOEM_SILO_POSTER_KEY, now: clock }),
    now: clock,
  });
  registerHistoryRoutes(router, { core, requireSiloAdmin, rateLimiter, now: clock });
  registerPosterRoute(router, {
    core,
    rateLimiter,
    posterKey: env.BLOEM_SILO_POSTER_KEY,
    now: clock,
    logger,
  });
  // Silo client apps' card artwork (catalog.js), read with the service token like the posters.
  registerImageRoute(router, {
    core,
    rateLimiter,
    posterKey: env.BLOEM_SILO_POSTER_KEY,
    now: clock,
    logger,
  });

  registerCatalogRoutes(router, { ...clientDeps, requireSiloUser });
  registerPlaybackRoutes(router, { ...clientDeps, requireSiloUser });

  router.use(['/api/v2', '/api/bloem/silo'], rateLimiter, notFound);
  router.use(errorHandler(logger));
  return router;
}
