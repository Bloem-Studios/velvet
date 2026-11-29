/**
 * Cross-site request protection for cookie-authenticated mutations.
 *
 * The browser session cookie is `SameSite=Lax`, which still rides along on some cross-site
 * requests (and on every same-site one, including sibling subdomains). This guard rejects a
 * POST/PUT/PATCH/DELETE that carries the session cookie unless the browser says it came from
 * this origin, `PUBLIC_URL`, or an `ALLOWED_ORIGINS` entry:
 *
 * - An `Origin` header must be one of those origins. `null` is accepted only with
 *   `Sec-Fetch-Site: same-origin`: Web's `Referrer-Policy: no-referrer` makes a browser send
 *   `Origin: null` on its own form POSTs (sign-out). An allowlisted origin is accepted even though
 *   the browser labels it `Sec-Fetch-Site: cross-site`.
 * - Otherwise `Sec-Fetch-Site` must be `same-origin` or `none` (typed or bookmarked).
 * - With neither header the request is allowed. Every current browser sends `Origin` on these
 *   methods, so a request without both comes from a native client, a script, or a browser too
 *   old to send them; rejecting those would break native clients without stopping an attack a
 *   modern browser can make.
 *
 * Same-origin uses `req.protocol` and the `Host` header. Under the gateway's trust policy
 * (client-address.js), `req.protocol` is the listed proxy's forwarded protocol, and the socket's
 * protocol from any other peer or with no proxies listed; `PUBLIC_URL` covers proxies that rewrite
 * `Host` and a deployment whose proxy is not listed.
 *
 * Not inspected: requests without the session cookie (unless `requireSessionCookie` is false,
 * used when authentication is disabled and every caller has administrator authority), requests
 * with an `Authorization` header (device or hub tokens; a cross-site page cannot attach one
 * without a CORS preflight, which the gateway grants only to `ALLOWED_ORIGINS`), and routes the
 * caller marks exempt via `isExempt`.
 */
const UNSAFE_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

const toOrigin = (value) => {
  if (typeof value !== 'string' || value === '' || value === 'null') return null;
  try {
    const { origin } = new URL(value);
    return origin === 'null' ? null : origin;
  } catch {
    return null;
  }
};

export const hasCookie = (req, name) => {
  const header = req.headers.cookie;
  if (typeof header !== 'string') return false;
  return header.split(';').some((pair) => pair.trim().startsWith(`${name}=`));
};

export function createCrossSiteRequestGuard({
  cookieName,
  allowedOrigins = [],
  publicUrl = '',
  requireSessionCookie = true,
  isExempt = () => false,
} = {}) {
  const allowlisted = new Set(allowedOrigins.map(toOrigin).filter(Boolean));
  const publicOrigin = toOrigin(publicUrl);

  const isTrusted = (req) => {
    const origin = req.headers.origin;
    if (typeof origin === 'string') {
      // Under Web's Referrer-Policy: no-referrer a browser sends Origin: null on a form POST
      // from this origin (the sign-out form). Sec-Fetch-Site is set by the browser, never by
      // the page, so null with same-origin is this origin's own form.
      if (origin === 'null' && req.headers['sec-fetch-site'] === 'same-origin') return true;
      const normalized = toOrigin(origin);
      if (!normalized) return false;
      if (allowlisted.has(normalized)) return true;
      if (req.headers['sec-fetch-site'] === 'cross-site') return false;
      return (
        normalized === publicOrigin ||
        normalized === toOrigin(`${req.protocol}://${req.get('host')}`)
      );
    }
    const site = req.headers['sec-fetch-site'];
    if (typeof site === 'string') return site === 'same-origin' || site === 'none';
    return true;
  };

  return (req, res, next) => {
    if (!UNSAFE_METHODS.has(req.method)) return next();
    if (requireSessionCookie && !hasCookie(req, cookieName)) return next();
    if (req.headers.authorization) return next();
    if (isExempt(req)) return next();
    if (isTrusted(req)) return next();
    return res
      .status(403)
      .json({ error: 'Cross-site request rejected', code: 'cross_site_request_rejected' });
  };
}
