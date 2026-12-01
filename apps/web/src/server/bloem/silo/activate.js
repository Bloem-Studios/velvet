import express, { Router } from 'express';

import { CORE_TIMEOUT_MS } from './core.js';
import { randomToken, safeEqual } from './crypto.js';
import { createDeviceFlowStore, normalizeUserCode } from './deviceFlow.js';
import { velvetAccountDigest } from './identity.js';

// Bloem: Silo's device-code approval page, `/activate` (the `verification_uri` of POST /api/v2/auth/device/start,
// clientAuth.js). A person signed in to Velvet's web (Authentik) types the code a TV shows, checks the device and
// its match words, and approves: the gateway then makes a Velvet app password (device credential) for that device
// with Core `POST /api/v1/account/device-credentials`, as the person (their own OIDC access token from the browser
// session, refreshed once on a 401), and hands it to the device's next poll sealed (deviceFlow.js).
//
// Mounted by server.js after the session middleware, the cross-site request guard and the browser sign-in
// redirect, so a signed-out GET is sent through Velvet's sign-in and back. Plain server-rendered pages: no
// scripts, no external assets (inline styles only, which Velvet's CSP allows), Velvet's dark palette, readable on a
// phone. The POST also carries a per-session form token. Codes, tokens and app passwords never reach a log.

export const ACTIVATE_PATH = '/activate';
const FORM_TOKEN_KEY = 'bloemSiloActivateFormToken';
const MAX_CREDENTIAL_NAME = 100;

const escapeHtml = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (character) =>
      ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[character]
  );

const STYLE = `
:root{color-scheme:dark}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px 16px;
background:#141417;color:#e8e8ec;font:16px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',system-ui,sans-serif}
main{width:100%;max-width:420px;background:#1c1c20;border:1px solid #28282e;border-radius:16px;padding:28px 24px}
h1{margin:0 0 8px;font-size:22px;font-weight:600;letter-spacing:-.01em}
p{margin:0 0 16px;color:#9696a0}
p.lead{color:#d0d0d6}
label{display:block;margin:0 0 8px;font-size:14px;color:#d0d0d6}
input[type=text]{width:100%;padding:12px 14px;font-size:20px;letter-spacing:.12em;text-transform:uppercase;
background:#141417;color:#e8e8ec;border:1px solid #28282e;border-radius:10px;outline:none}
input[type=text]:focus{border-color:#e8e8ec}
.actions{display:flex;gap:12px;margin-top:20px;flex-wrap:wrap}
button,.button{flex:1 1 140px;display:inline-block;text-align:center;text-decoration:none;padding:12px 16px;
font:inherit;font-weight:600;border-radius:999px;border:1px solid transparent;cursor:pointer}
.primary{background:#e8e8ec;color:#141417}
.secondary{background:#232328;color:#e8e8ec;border-color:#28282e}
.device{background:#141417;border:1px solid #28282e;border-radius:12px;padding:14px 16px;margin:0 0 16px}
.device dt{font-size:13px;color:#9696a0}
.device dd{margin:0 0 10px;font-size:17px;color:#e8e8ec;overflow-wrap:anywhere}
.device dd:last-child{margin-bottom:0}
.match{font-size:20px;font-weight:600}
.error{color:#fca5a5}
.done{color:#86efac}
`;

const page = (title, body) => `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>${escapeHtml(title)} · Velvet</title>
<style>${STYLE}</style>
</head>
<body><main>${body}</main></body>
</html>`;

const codeForm = ({ code = '', error = '' } = {}) =>
  page(
    'Sign in a device',
    `<h1>Sign in a device</h1>
<p class="lead">Enter the code your TV or app shows.</p>
${error ? `<p class="error" role="alert">${escapeHtml(error)}</p>` : ''}
<form method="get" action="${ACTIVATE_PATH}">
<label for="code">Code</label>
<input id="code" name="code" type="text" inputmode="text" autocomplete="one-time-code" autocapitalize="characters"
 spellcheck="false" maxlength="16" placeholder="XXXX-XXXX" value="${escapeHtml(code)}" required autofocus>
<div class="actions"><button class="primary" type="submit">Continue</button></div>
</form>`
  );

const confirmPage = ({ lookup, formToken }) =>
  page(
    'Approve sign-in',
    `<h1>Approve this device?</h1>
<p class="lead">It will sign in to Velvet as you, with its own app password (Settings, Devices).</p>
<dl class="device">
<dt>Device</dt><dd>${escapeHtml(lookup.deviceName)}</dd>
${lookup.devicePlatform ? `<dt>Platform</dt><dd>${escapeHtml(lookup.devicePlatform)}</dd>` : ''}
<dt>The device shows</dt><dd class="match">${escapeHtml(lookup.matchCode)}</dd>
</dl>
<p>Approve only if the words above match the ones on your screen.</p>
<form method="post" action="${ACTIVATE_PATH}">
<input type="hidden" name="code" value="${escapeHtml(lookup.userCode)}">
<input type="hidden" name="form_token" value="${escapeHtml(formToken)}">
<div class="actions">
<button class="primary" type="submit" name="decision" value="approve">Approve</button>
<button class="secondary" type="submit" name="decision" value="deny">Deny</button>
</div>
</form>`
  );

const messagePage = (title, message, { tone = '', again = true } = {}) =>
  page(
    title,
    `<h1>${escapeHtml(title)}</h1>
<p class="${tone}">${escapeHtml(message)}</p>
${again ? `<div class="actions"><a class="button secondary" href="${ACTIVATE_PATH}">Enter another code</a></div>` : ''}`
  );

const STATUS_MESSAGES = Object.freeze({
  approved: ['Already approved', 'This device has been approved already.'],
  consumed: ['Already signed in', 'This device has signed in already.'],
  denied: ['Sign-in denied', 'This sign-in was denied. Start again on the device.'],
  expired: ['Code expired', 'This code has expired. Start again on the device for a new one.'],
});

/** The signed-in browser user and their OIDC access token, or null. */
const browserUser = (req) => {
  const user = req.session?.user;
  const accessToken = req.session?.tokens?.access_token;
  if (!user || typeof user.id !== 'string' || !user.id) return null;
  if (typeof accessToken !== 'string' || !accessToken.trim()) return null;
  return { user, accessToken: accessToken.trim() };
};

const text = (value) => (typeof value === 'string' && value.trim() ? value.trim() : null);

class ActivateError extends Error {
  constructor(kind) {
    super(`activate: ${kind}`);
    this.name = 'ActivateError';
    this.kind = kind;
  }
}

/**
 * The /activate pages. Deps: store, tokenKey, coreBaseUrl, fetchImpl, rateLimiter, logger, now,
 * refreshSessionAccessToken(req) → new access token (the gateway's OIDC session renewal), and
 * deviceCredentials (to read the account id of a new app password when the session has no issuer).
 */
export function createActivatePages({
  store,
  tokenKey,
  coreBaseUrl,
  fetchImpl = fetch,
  rateLimiter = (req, res, next) => next(),
  logger,
  now = Date.now,
  refreshSessionAccessToken,
  deviceCredentials,
}) {
  const router = Router();
  const flows = createDeviceFlowStore({ store, tokenKey, now });
  const coreOrigin = typeof coreBaseUrl === 'string' ? coreBaseUrl.trim().replace(/\/+$/, '') : '';
  const formBody = express.urlencoded({ extended: false, limit: '4kb' });

  const log = (level, message, fields) => {
    try {
      logger?.[level]?.(message, fields);
    } catch {
      // Logging never changes an answer.
    }
  };

  const send = (res, status, html) => {
    res.set('Cache-Control', 'no-store');
    // The code is in the address; never pass it on.
    res.set('Referrer-Policy', 'no-referrer');
    return res.status(status).type('html').send(html);
  };

  const signInRedirect = (res, code) => {
    const normalized = normalizeUserCode(code);
    const back = normalized ? `${ACTIVATE_PATH}?code=${normalized}` : ACTIVATE_PATH;
    res.set('Cache-Control', 'no-store');
    return res.redirect(303, `/auth/login?returnTo=${encodeURIComponent(back)}`);
  };

  const formTokenFor = (req) => {
    let token = req.session[FORM_TOKEN_KEY];
    if (typeof token !== 'string' || !token) {
      token = randomToken();
      req.session[FORM_TOKEN_KEY] = token;
    }
    return token;
  };

  /** Core: a new general app password for the device, as the signed-in person. */
  const createCoreCredential = async (req, accessToken, deviceName) => {
    if (!coreOrigin) throw new ActivateError('unavailable');
    const call = async (token) => {
      try {
        return await fetchImpl(`${coreOrigin}/api/v1/account/device-credentials`, {
          method: 'POST',
          headers: {
            Authorization: `Bearer ${token}`,
            'Velvet-API-Version': 'v1',
            Accept: 'application/json',
            'Content-Type': 'application/json',
          },
          body: JSON.stringify({ deviceName, purpose: 'general' }),
          redirect: 'error',
          signal: AbortSignal.timeout(CORE_TIMEOUT_MS),
        });
      } catch {
        throw new ActivateError('unavailable');
      }
    };
    let response = await call(accessToken);
    if (response.status === 401 && typeof refreshSessionAccessToken === 'function') {
      await response.body?.cancel?.().catch(() => {});
      let renewed;
      try {
        renewed = await refreshSessionAccessToken(req);
      } catch {
        renewed = null;
      }
      if (typeof renewed !== 'string' || !renewed.trim()) throw new ActivateError('session');
      response = await call(renewed.trim());
    }
    let body;
    try {
      body = await response.json();
    } catch {
      body = null;
    }
    if (response.status === 201 || response.status === 200) {
      if (
        typeof body?.username !== 'string' ||
        !body.username ||
        typeof body?.code !== 'string' ||
        !body.code
      ) {
        throw new ActivateError('unavailable');
      }
      return { username: body.username, code: body.code };
    }
    if (response.status === 401) throw new ActivateError('session');
    if (response.status === 409) throw new ActivateError('limit');
    if (response.status === 429) throw new ActivateError('throttled');
    if (response.status === 403) throw new ActivateError('forbidden');
    log('error', 'Silo device sign-in: Velvet Core did not make the app password', {
      status: response.status,
    });
    throw new ActivateError('unavailable');
  };

  /** The account a new app password belongs to: Core's account digest for the session's person. */
  const accountFor = async (user, credential, req) => {
    let accountDigest = null;
    if (text(user.issuer)) {
      accountDigest = velvetAccountDigest(user.issuer, user.id);
    } else if (typeof deviceCredentials?.validateUsernameCode === 'function') {
      const info = await deviceCredentials
        .validateUsernameCode(credential.username, credential.code, {
          protocol: 'jellyfin',
          source: req.ip,
        })
        .catch(() => null);
      accountDigest = typeof info?.accountId === 'string' ? info.accountId : null;
    }
    if (!accountDigest) throw new ActivateError('unavailable');
    const profile = user.profile && typeof user.profile === 'object' ? user.profile : {};
    return {
      accountDigest,
      username: text(profile.preferred_username) ?? text(user.email) ?? credential.username,
      displayName: text(user.name),
      email: text(user.email),
    };
  };

  router.get(ACTIVATE_PATH, rateLimiter, async (req, res) => {
    const signedIn = browserUser(req);
    const code = typeof req.query.code === 'string' ? req.query.code : '';
    if (!signedIn) return signInRedirect(res, code);
    if (!code) return send(res, 200, codeForm());
    if (!normalizeUserCode(code)) {
      return send(
        res,
        200,
        codeForm({ code, error: 'That is not a valid code. Check it and try again.' })
      );
    }
    let lookup;
    try {
      lookup = await flows.lookup(code);
    } catch (error) {
      log('error', 'Silo device sign-in: the request store failed', {
        reason: error?.code || error?.name,
      });
      return send(
        res,
        503,
        messagePage('Try again', 'Velvet could not look up the code. Try again in a moment.')
      );
    }
    if (!lookup) {
      return send(
        res,
        200,
        codeForm({ code, error: 'That code is not known. Check it, or start again on the device.' })
      );
    }
    if (lookup.status !== 'pending') {
      const [title, message] = STATUS_MESSAGES[lookup.status] ?? STATUS_MESSAGES.expired;
      return send(res, 200, messagePage(title, message));
    }
    return send(res, 200, confirmPage({ lookup, formToken: formTokenFor(req) }));
  });

  router.post(ACTIVATE_PATH, rateLimiter, formBody, async (req, res) => {
    const body = req.body && typeof req.body === 'object' ? req.body : {};
    const code = typeof body.code === 'string' ? body.code : '';
    const signedIn = browserUser(req);
    if (!signedIn) return signInRedirect(res, code);
    const expected = req.session[FORM_TOKEN_KEY];
    if (typeof body.form_token !== 'string' || !safeEqual(body.form_token, expected)) {
      return send(
        res,
        403,
        messagePage('Try again', 'This form has expired. Open the code again.')
      );
    }
    if (!normalizeUserCode(code)) {
      return send(
        res,
        400,
        codeForm({ code, error: 'That is not a valid code. Check it and try again.' })
      );
    }
    const decision =
      body.decision === 'deny' ? 'deny' : body.decision === 'approve' ? 'approve' : null;
    if (!decision) return send(res, 400, messagePage('Try again', 'Choose Approve or Deny.'));

    let outcome;
    try {
      if (decision === 'deny') {
        outcome = await flows.deny(code);
      } else {
        outcome = await flows.approve(code, async ({ deviceName }) => {
          const name = `${deviceName || 'Silo app'} (Silo)`.slice(0, MAX_CREDENTIAL_NAME);
          const credential = await createCoreCredential(req, signedIn.accessToken, name);
          const account = await accountFor(signedIn.user, credential, req);
          return { account, credential };
        });
      }
    } catch (error) {
      const kind = error instanceof ActivateError ? error.kind : 'unavailable';
      if (!(error instanceof ActivateError)) {
        log('error', 'Silo device sign-in: the request store failed', {
          reason: error?.code || error?.name,
        });
      }
      if (kind === 'session') return signInRedirect(res, code);
      if (kind === 'limit') {
        return send(
          res,
          409,
          messagePage(
            'Too many app passwords',
            'Your account has the most app passwords Velvet allows. Remove one under Settings, Devices, then try again.'
          )
        );
      }
      if (kind === 'throttled') {
        return send(
          res,
          429,
          messagePage(
            'Try again later',
            'Too many app passwords were made just now. Try again in a few minutes.'
          )
        );
      }
      if (kind === 'forbidden') {
        return send(
          res,
          403,
          messagePage('Not allowed', 'This Velvet account cannot make app passwords.')
        );
      }
      return send(
        res,
        503,
        messagePage('Try again', 'Velvet could not finish the sign-in. Try again in a moment.')
      );
    }
    if (!outcome) {
      return send(
        res,
        200,
        codeForm({ code, error: 'That code is not known. Check it, or start again on the device.' })
      );
    }
    if (outcome.status === 'approved' && decision === 'approve') {
      return send(
        res,
        200,
        messagePage('Device approved', 'The device is signing in now. You can close this page.', {
          tone: 'done',
          again: false,
        })
      );
    }
    if (outcome.status === 'denied' && decision === 'deny') {
      return send(
        res,
        200,
        messagePage('Sign-in denied', 'The device was not signed in.', { again: false })
      );
    }
    const [title, message] = STATUS_MESSAGES[outcome.status] ?? STATUS_MESSAGES.expired;
    return send(res, 200, messagePage(title, message));
  });

  return router;
}
