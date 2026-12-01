import express from 'express';
import { calculatePKCECodeChallenge, randomPKCECodeVerifier } from 'openid-client';

import { hasVelvetAdministratorClaim } from '../../../platform/admin/adminAccessClaims.js';
import { pushAccountProfile } from '../accountProfile.js';
import { randomToken, safeEqual, sha256b64url } from './crypto.js';
import { velvetAccountDigest } from './identity.js';
import { FLOW_TTL_SECONDS } from './tokenStore.js';

// Bloem: Silo's native OAuth/PKCE sign-in, run in front of Authentik, for the Bloem Admin apps.
// Contract: bloem-server internal/apiv2/oauth_handshakes.go (startNativeOAuthLogin),
// internal/auth/oauth_handler.go (ServeStart, nativeRedirect), internal/apiv2/auth.go
// (completeOAuthLogin, logout) and auth_sessions.go (listAuthProviders, refreshSession).
//
// 1. The app opens NATIVE_START_PATH with an S256 code_challenge and its app_state. The façade keeps
//    a single-use flow (10 min) whose id is the Authentik `state`, sets the browser-binding cookie
//    (its hash is in the flow, as Silo's binder) and sends the browser to Authentik with its own
//    callback, the web's scopes plus `offline_access`, a nonce and PKCE.
// 2. Authentik returns to FACADE_CALLBACK_PATH. The façade takes the flow, requires the binder
//    cookie of the browser that started it (else a plain-text 400, no redirect), exchanges the code,
//    reads UserInfo and requires the web's administrator role. It answers the app redirect
//    org.siloserver.silo:/auth/callback with a single-use 60 s completion code bound to the app's
//    challenge, or with error=not_permitted|provider_unavailable|login_failed (Silo's reasons,
//    which both apps word for the person). Every app redirect carries state, server and iss (the
//    public origin), as Silo's do.
// 3. The app redeems the code with its code_verifier for façade tokens; every refresh re-checks
//    the person with Authentik (refresh grant, UserInfo, admin role) and a failure ends the family.
//
// Configuration and outage failures (Authentik, the store) log at error, which the gateway keeps by
// default; one person's own outcome (a foreign browser, a refused re-check) at warn.
// Tokens, codes, emails and addresses never reach a log.

export const SERVER_NAME = 'Velvet';
export const NATIVE_START_PATH = '/api/v2/auth/oauth/1/native/start';
export const FACADE_CALLBACK_PATH = '/api/bloem/silo/oauth/callback';
export const APP_REDIRECT_URI = 'org.siloserver.silo:/auth/callback';
// The browser-binding cookie (Silo's binder): set by the native start, required by the callback.
export const BINDER_COOKIE = 'bloem_silo_oauth_binder';
const BINDER_COOKIE_OPTIONS = Object.freeze({
  httpOnly: true,
  secure: true,
  sameSite: 'lax',
  path: FACADE_CALLBACK_PATH,
});
const DEFAULT_WEB_SCOPE = 'openid profile email';

/**
 * The façade's Authentik scopes: the web sign-in's configured scopes (oidc-session-settings.js,
 * `groups` by default, under which Authentik releases the "Velvet: roles" admin role) plus
 * offline_access, which the façade's re-checks need. Deduplicated, in order.
 */
export const facadeScope = (webScope = DEFAULT_WEB_SCOPE) => {
  const names = String(webScope || DEFAULT_WEB_SCOPE)
    .split(/\s+/)
    .filter(Boolean);
  return [...new Set([...names, 'offline_access'])].join(' ');
};

// auth.ValidCodeChallenge: 43 characters of unpadded base64url (SHA-256).
const CODE_CHALLENGE = /^[A-Za-z0-9_-]{43}$/;
// auth.ValidAppState: 1 to 512 RFC 3986 unreserved characters.
const APP_STATE = /^[A-Za-z0-9._~-]{1,512}$/;
// Façade bearer values (flow ids, access tokens): 32 random bytes in base64url.
const FACADE_TOKEN = /^[A-Za-z0-9_-]{43}$/;
// completeOAuthLogin's body limits.
const MAX_CODE_LENGTH = 128;
const MAX_VERIFIER_LENGTH = 128;
const MAX_REFRESH_TOKEN_LENGTH = 4096;

// `password_login` is set per router: true when Velvet app passwords can be checked (clientAuth.js).
const PROVIDERS = Object.freeze({
  items: [
    {
      id: '1',
      display_name: 'Authentik',
      mode: 'oauth',
      default: true,
      native_start_path: NATIVE_START_PATH,
    },
  ],
});

const isNonEmptyString = (value) => typeof value === 'string' && value !== '';
const text = (value) => (typeof value === 'string' && value.trim() !== '' ? value.trim() : null);

export const sendError = (res, status, code) => res.status(status).json({ error: code });

const noStore = (res) => {
  res.set('Cache-Control', 'no-store');
  res.set('Referrer-Policy', 'no-referrer');
};

// Handshake failures are plain text, as Silo's http.Error answers them.
const plainBadRequest = (res, message) => res.status(400).type('text/plain').send(message);

/** One cookie's value from a Cookie header, or null. */
const cookieValue = (header, name) => {
  if (typeof header !== 'string') return null;
  for (const part of header.split(';')) {
    const at = part.indexOf('=');
    if (at > 0 && part.slice(0, at).trim() === name) return part.slice(at + 1).trim();
  }
  return null;
};

/** The façade bearer token of a request, or null. Only façade-shaped values are looked up. */
export const bearerToken = (req) => {
  const match = /^Bearer\s+(\S+)$/i.exec(String(req.headers.authorization ?? '').trim());
  return match && FACADE_TOKEN.test(match[1]) ? match[1] : null;
};

/**
 * Admin routes: a live façade access token, else 401 {"error":"unauthenticated"}. Every façade
 * token belongs to an Authentik administrator (checked at sign-in and every refresh), so there is
 * no 403 here. The gateway's own token and browser sessions are never façade tokens.
 */
export function createRequireSiloAdmin(tokens) {
  return async (req, res, next) => {
    const token = bearerToken(req);
    if (!token) return sendError(res, 401, 'unauthenticated');
    let identity;
    try {
      identity = await tokens.verifyAccessToken(token);
    } catch (error) {
      return next(error);
    }
    if (!identity) return sendError(res, 401, 'unauthenticated');
    req.siloIdentity = identity;
    return next();
  };
}

/** The identity the façade keeps for a person, from Authentik UserInfo. */
const identityFromUserInfo = (userinfo, issuer) => {
  const email = text(userinfo.email);
  const username = text(userinfo.preferred_username);
  return {
    subject: userinfo.sub,
    issuer,
    accountDigest: velvetAccountDigest(issuer, userinfo.sub),
    // The web's session name: name, else preferred_username, else email.
    displayName: text(userinfo.name) ?? username ?? email,
    email,
    username,
  };
};

/**
 * `user` in the token responses: Silo's Account fields the apps decode (iOS LoggedInUser needs id,
 * username, email, role, permissions, download_allowed and password_change_required) plus the
 * façade's display_name and is_admin. The id is Core's account digest, a string as in v2.
 */
const userView = (identity) => {
  const username = identity.username ?? identity.email ?? identity.subject;
  return {
    id: identity.accountDigest,
    username,
    display_name: identity.displayName ?? username,
    is_admin: true,
    email: identity.email ?? '',
    role: 'admin',
    permissions: [],
    download_allowed: false,
    password_change_required: false,
  };
};

/** completeOAuthLogin's OAuthCompletion (also the refresh answer, a superset of RefreshedTokens). */
const tokenResponse = (issued, identity) => ({
  access_token: issued.accessToken,
  refresh_token: issued.refreshToken,
  expires_in: issued.expiresIn,
  token_type: 'Bearer',
  next: '/',
  user: userView(identity),
});

/** An error's OAuth code or class name: never its message, which may echo a value. */
const reasonOf = (error) =>
  (typeof error?.error === 'string' && error.error) ||
  (typeof error?.code === 'string' && error.code) ||
  error?.name ||
  'error';

/**
 * Registers the discovery and sign-in routes on `router`. `tokens` is the Task 1 token store,
 * `oidc` the gateway's openid-client object, `publicUrl` Velvet's PUBLIC_URL.
 */
export function registerAuthRoutes(
  router,
  {
    tokens,
    oidc,
    discover,
    logger,
    rateLimiter,
    publicUrl,
    serverId,
    coreBaseUrl,
    fetchImpl,
    scope,
    passwordLogin = false,
  }
) {
  const publicBase = publicUrl.replace(/\/+$/, '');
  const publicOrigin = new URL(publicBase).origin;
  const callbackUri = `${publicBase}${FACADE_CALLBACK_PATH}`;
  const jsonBody = express.json({ limit: '16kb' });
  const authentikScope = facadeScope(scope);
  const pkceVerifier = oidc.randomPKCECodeVerifier ?? randomPKCECodeVerifier;
  const pkceChallenge = oidc.calculatePKCECodeChallenge ?? calculatePKCECodeChallenge;

  const warn = (message, fields) => {
    try {
      logger?.warn?.(message, fields);
    } catch {
      // Logging never changes an answer.
    }
  };

  const logError = (message, fields) => {
    try {
      logger?.error?.(message, fields);
    } catch {
      // Logging never changes an answer.
    }
  };

  /** The app redirect: `values` plus state's companions iss and server (appRedirect in Silo). */
  const appRedirect = (values) => {
    const query = new URLSearchParams(values);
    query.set('iss', publicOrigin);
    query.set('server', serverId);
    return `${APP_REDIRECT_URI}?${query}`;
  };

  /** The origin a request arrived on, from the gateway's trusted protocol and host. */
  const requestOrigin = (req) => {
    try {
      return new URL(`${req.protocol}://${req.host}`).origin;
    } catch {
      return null;
    }
  };

  /** Phase 3's profile push, as the person, with their Authentik access token; never awaited. */
  const pushProfile = (identity, accessToken) => {
    if (!isNonEmptyString(accessToken)) return;
    void pushAccountProfile({
      baseUrl: coreBaseUrl,
      accessToken,
      user: {
        name: identity.displayName ?? '',
        email: identity.email ?? '',
        profile: { preferred_username: identity.username ?? '' },
      },
      fetchImpl,
      logger,
    });
  };

  router.get('/api/v2/auth/providers', rateLimiter, (req, res) => {
    res.set('Cache-Control', 'no-store');
    res.json({ password_login: passwordLogin === true, ...PROVIDERS });
  });

  router.get(NATIVE_START_PATH, rateLimiter, async (req, res) => {
    noStore(res);
    const {
      code_challenge: codeChallenge,
      code_challenge_method: method,
      app_state: appState,
    } = req.query;
    // The order of Silo's checks: method, start origin, then challenge and app state.
    if (method !== 'S256') return plainBadRequest(res, 'code_challenge_method must be S256');
    if (requestOrigin(req) !== publicOrigin) {
      return plainBadRequest(
        res,
        'App sign-in is not available on this server address. Add the server with its public address, then try again.'
      );
    }
    if (typeof codeChallenge !== 'string' || !CODE_CHALLENGE.test(codeChallenge)) {
      return plainBadRequest(res, 'code_challenge must be an S256 challenge');
    }
    if (typeof appState !== 'string' || !APP_STATE.test(appState)) {
      return plainBadRequest(res, 'app_state must be 1 to 512 unreserved characters');
    }
    // From here a failure goes back to the app, which can tell the person.
    const fail = (reason) => res.redirect(302, appRedirect({ error: reason, state: appState }));
    let configuration;
    let flowId;
    let nonce;
    let authentikChallenge;
    // The browser that started the flow must be the one that finishes it (Silo's binder): a code
    // for an admin's browser never reaches a start someone else opened with their own challenge.
    const binder = randomToken();
    try {
      configuration = await discover();
    } catch (error) {
      logError('Silo sign-in could not start: Authentik discovery failed', {
        reason: reasonOf(error),
      });
      return fail('provider_unavailable');
    }
    try {
      nonce = oidc.randomNonce();
      const authentikCodeVerifier = pkceVerifier();
      authentikChallenge = await pkceChallenge(authentikCodeVerifier);
      flowId = await tokens.createFlow({
        codeChallenge,
        appState,
        nonce,
        binderHash: sha256b64url(binder),
        authentikCodeVerifier,
      });
    } catch (error) {
      logError('Silo sign-in could not start', { reason: reasonOf(error) });
      return fail('login_failed');
    }
    const authorizeUrl = oidc.buildAuthorizationUrl(configuration, {
      redirect_uri: callbackUri,
      scope: authentikScope,
      state: flowId,
      nonce,
      code_challenge: authentikChallenge,
      code_challenge_method: 'S256',
    });
    res.cookie(BINDER_COOKIE, binder, {
      ...BINDER_COOKIE_OPTIONS,
      maxAge: FLOW_TTL_SECONDS * 1000,
    });
    return res.redirect(302, authorizeUrl.href);
  });

  router.get(FACADE_CALLBACK_PATH, rateLimiter, async (req, res) => {
    noStore(res);
    // The binder serves one callback, whatever its outcome.
    const binder = cookieValue(req.headers.cookie, BINDER_COOKIE);
    res.clearCookie(BINDER_COOKIE, BINDER_COOKIE_OPTIONS);
    const state = req.query.state;
    let flow = null;
    if (typeof state === 'string' && FACADE_TOKEN.test(state)) {
      try {
        flow = await tokens.takeFlow(state);
      } catch (error) {
        logError('Silo sign-in flow could not be read', { reason: reasonOf(error) });
      }
    }
    // Without the flow there is no app state to answer the app with.
    if (!flow) {
      return plainBadRequest(
        res,
        'This sign-in is unknown or has expired. Start it again in the app.'
      );
    }
    // Checked before any app redirect: a browser without the start's binder learns nothing about
    // where the flow would have gone.
    if (
      !isNonEmptyString(binder) ||
      !isNonEmptyString(flow.binderHash) ||
      !safeEqual(sha256b64url(binder), flow.binderHash)
    ) {
      warn('Silo sign-in callback without the browser that started it');
      return plainBadRequest(
        res,
        'This sign-in did not start in this browser. Start it again in the app.'
      );
    }
    const fail = (reason) =>
      res.redirect(302, appRedirect({ error: reason, state: flow.appState }));
    if (req.query.error !== undefined) {
      // Authentik's access_denied: its policy refused the person (not in the Velvet group).
      return fail(req.query.error === 'access_denied' ? 'not_permitted' : 'login_failed');
    }

    let configuration;
    let issuer;
    let grant;
    let userinfo;
    try {
      configuration = await discover();
      issuer = configuration.serverMetadata().issuer;
      const currentUrl = new URL(callbackUri);
      const queryStart = req.originalUrl.indexOf('?');
      currentUrl.search = queryStart >= 0 ? req.originalUrl.slice(queryStart) : '';
      grant = await oidc.authorizationCodeGrant(configuration, currentUrl, {
        expectedState: state,
        ...(flow.nonce ? { expectedNonce: flow.nonce } : {}),
        ...(flow.authentikCodeVerifier ? { pkceCodeVerifier: flow.authentikCodeVerifier } : {}),
      });
    } catch (error) {
      logError('Silo sign-in: the Authentik code exchange failed', { reason: reasonOf(error) });
      return fail('login_failed');
    }
    if (!isNonEmptyString(grant?.access_token)) return fail('login_failed');
    // A façade refresh token must be re-checkable with Authentik, so no Authentik refresh token
    // (offline_access refused) means no sign-in.
    if (!isNonEmptyString(grant.refresh_token)) {
      logError('Silo sign-in: Authentik returned no refresh token (offline_access)');
      return fail('login_failed');
    }
    const subject = typeof grant.claims === 'function' ? grant.claims()?.sub : undefined;
    if (!isNonEmptyString(subject) || !isNonEmptyString(issuer)) return fail('login_failed');
    try {
      userinfo = await oidc.fetchUserInfo(configuration, grant.access_token, subject);
    } catch (error) {
      logError('Silo sign-in: Authentik UserInfo failed', { reason: reasonOf(error) });
      return fail('login_failed');
    }
    if (!userinfo || userinfo.sub !== subject) return fail('login_failed');
    // The web's administrator check (requireAdmin → isVelvetAdministrator): the "admin" role in
    // UserInfo, which Authentik maps from the Velvet Admins group.
    if (!hasVelvetAdministratorClaim(userinfo)) return fail('not_permitted');

    let code;
    try {
      code = await tokens.createCompletionCode({
        codeChallenge: flow.codeChallenge,
        identity: identityFromUserInfo(userinfo, issuer),
        authentikRefreshToken: grant.refresh_token,
        authentikAccessToken: grant.access_token,
      });
    } catch (error) {
      logError('Silo sign-in: the completion code could not be stored', {
        reason: reasonOf(error),
      });
      return fail('login_failed');
    }
    return res.redirect(302, appRedirect({ code, state: flow.appState }));
  });

  router.post('/api/v2/auth/oauth/complete', rateLimiter, jsonBody, async (req, res, next) => {
    noStore(res);
    const { code, code_verifier: codeVerifier } = req.body ?? {};
    if (
      !isNonEmptyString(code) ||
      !isNonEmptyString(codeVerifier) ||
      code.length > MAX_CODE_LENGTH ||
      codeVerifier.length > MAX_VERIFIER_LENGTH
    ) {
      return sendError(res, 400, 'invalid_request');
    }
    try {
      // Unknown, used, expired or a wrong verifier: one answer (the code is burned either way).
      const redeemed = await tokens.redeemCompletionCode(code, codeVerifier);
      if (!redeemed) return sendError(res, 400, 'invalid_grant');
      const issued = await tokens.issueTokens(redeemed.identity, redeemed.authentikRefreshToken);
      pushProfile(redeemed.identity, redeemed.authentikAccessToken);
      return res.json(tokenResponse(issued, redeemed.identity));
    } catch (error) {
      return next(error);
    }
  });

  /**
   * Re-checks a family with Authentik: refresh grant, UserInfo for the same subject, admin role.
   * Returns the fresh identity and Authentik tokens, or null when the person may not continue.
   */
  const recheck = async ({ identity, authentikRefreshToken }) => {
    let grant;
    let userinfo;
    try {
      const configuration = await discover();
      grant = await oidc.refreshTokenGrant(configuration, authentikRefreshToken);
      if (!isNonEmptyString(grant?.access_token)) return null;
      userinfo = await oidc.fetchUserInfo(configuration, grant.access_token, identity.subject);
    } catch (error) {
      warn('Silo refresh: the Authentik re-check failed', { reason: reasonOf(error) });
      return null;
    }
    if (!userinfo || userinfo.sub !== identity.subject) return null;
    if (!hasVelvetAdministratorClaim(userinfo)) return null;
    return {
      // The issuer (and so the account digest) stays the one the family signed in with.
      identity: identityFromUserInfo(userinfo, identity.issuer),
      // Rotating providers return a new refresh token; the old one is then spent.
      authentikRefreshToken: isNonEmptyString(grant.refresh_token)
        ? grant.refresh_token
        : authentikRefreshToken,
      accessToken: grant.access_token,
    };
  };

  router.post('/api/v2/auth/refresh', rateLimiter, jsonBody, async (req, res, next) => {
    noStore(res);
    const refreshToken = req.body?.refresh_token;
    if (!isNonEmptyString(refreshToken) || refreshToken.length > MAX_REFRESH_TOKEN_LENGTH) {
      return sendError(res, 400, 'invalid_request');
    }
    try {
      const used = await tokens.useRefreshToken(refreshToken);
      if (!used) return sendError(res, 401, 'invalid_token');
      const fresh = await recheck(used);
      if (!fresh) {
        try {
          await tokens.revokeFamily(used.familyId);
        } catch (error) {
          // The refresh token is spent already; the access token ends within the hour.
          logError('Silo refresh: the family could not be revoked after a failed re-check', {
            reason: reasonOf(error),
          });
        }
        return sendError(res, 401, 'session_expired');
      }
      const issued = await tokens.issueTokens(
        fresh.identity,
        fresh.authentikRefreshToken,
        used.familyId
      );
      pushProfile(fresh.identity, fresh.accessToken);
      return res.json(tokenResponse(issued, fresh.identity));
    } catch (error) {
      return next(error);
    }
  });

  // Silo's logout ends the caller's login session: here, the access token's family.
  router.post('/api/v2/auth/logout', rateLimiter, async (req, res, next) => {
    noStore(res);
    const token = bearerToken(req);
    if (!token) return sendError(res, 401, 'unauthenticated');
    try {
      if (!(await tokens.revokeAccessTokenFamily(token))) {
        return sendError(res, 401, 'unauthenticated');
      }
      return res.status(204).end();
    } catch (error) {
      return next(error);
    }
  });
}
