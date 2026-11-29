import crypto from 'node:crypto';

/**
 * Browser session settings shared by startup and the request guards.
 *
 * With authentication enabled the session cookie is signed with `SESSION_SECRET`. A random
 * per-process fallback would sign everyone out on every restart and make replicas reject each
 * other's cookies, so startup refuses a missing or short secret instead. With authentication
 * disabled no real session exists and the random fallback is kept.
 */
export const SESSION_COOKIE_NAME = 'velvet.session';

/**
 * Attributes the session cookie is set with. Clearing it must repeat them: a browser only replaces
 * (and so deletes) a Secure cookie from a Set-Cookie that is Secure too.
 */
export const SESSION_COOKIE_OPTIONS = Object.freeze({ httpOnly: true, sameSite: 'lax', path: '/' });

/**
 * Options for `res.clearCookie` of the session cookie. The session middleware sets Secure
 * per request (`secure: 'auto'`, which follows `req.secure`), and `req.secure` follows the gateway's
 * trust policy (client-address.js), so both give the same answer. No `maxAge`: Express 4 would
 * let it override the immediate expiry.
 */
export const sessionCookieClearOptions = (req) => ({
  ...SESSION_COOKIE_OPTIONS,
  secure: req.secure === true,
});
export const MIN_SESSION_SECRET_LENGTH = 32;

export function resolveSessionSecret({ env = process.env, authDisabled = false } = {}) {
  const configured = typeof env.SESSION_SECRET === 'string' ? env.SESSION_SECRET : '';

  if (authDisabled) {
    return { secret: configured || crypto.randomBytes(64).toString('hex'), startupError: null };
  }

  if (configured.length >= MIN_SESSION_SECRET_LENGTH) {
    return { secret: configured, startupError: null };
  }

  // Worded so the structured logger's "secret <value>" redaction leaves the message intact.
  const problem = configured
    ? `It must be at least ${MIN_SESSION_SECRET_LENGTH} characters.`
    : 'It is not set.';
  return {
    secret: null,
    startupError:
      'Refusing to start: authentication is enabled, so browser sessions need a stable signing ' +
      `key in SESSION_SECRET, shared by every replica. ${problem} Generate one with ` +
      '`openssl rand -hex 32`.',
  };
}
