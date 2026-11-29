// Browser OIDC session settings. See docs/oidc-providers.md for per-provider guidance.
//
// Requested scopes are always `openid profile email`, plus two optional scopes:
// - `groups` (VELVET_OIDC_GROUPS_SCOPE, default true): Authelia, Pocket ID, Kanidm and Tinyauth
//   only release group membership for provider-side group rules when it is requested.
// - `offline_access` (VELVET_OIDC_OFFLINE_ACCESS, default true): asks for a refresh token, which
//   lets the gateway re-check the account at the provider every VELVET_OIDC_RECHECK_MINUTES.
//   Sessions without a refresh token end VELVET_SESSION_MAX_AGE_HOURS after sign-in instead.

const BASE_SCOPES = ['openid', 'profile', 'email'];

const DEFAULT_RECHECK_MINUTES = 30;
const MIN_RECHECK_MINUTES = 5;
const MAX_RECHECK_MINUTES = 720;

// The Web session cookie and its store entry live for 24 hours; a longer absolute limit could
// never take effect.
const DEFAULT_SESSION_MAX_AGE_HOURS = 12;
const MIN_SESSION_MAX_AGE_HOURS = 1;
const MAX_SESSION_MAX_AGE_HOURS = 24;

// A refresh token must outlive one re-check interval plus this margin, so that a session which
// was idle for a while can still be re-checked when it returns.
const REFRESH_LIFETIME_MARGIN_SECONDS = 60 * 60;

const parseBoolean = (value, fallback, name) => {
  const normalized = String(value ?? '')
    .trim()
    .toLowerCase();
  if (!normalized) return fallback;
  if (normalized === 'true') return true;
  if (normalized === 'false') return false;
  throw new Error(`${name} must be "true" or "false"`);
};

const parseWholeNumber = (value, fallback, { min, max }, name) => {
  const normalized = String(value ?? '').trim();
  if (!normalized) return fallback;
  if (!/^\d+$/.test(normalized)) {
    throw new Error(`${name} must be a whole number between ${min} and ${max}`);
  }
  const parsed = Number(normalized);
  if (parsed < min || parsed > max) {
    throw new Error(`${name} must be a whole number between ${min} and ${max}`);
  }
  return parsed;
};

/**
 * Resolves and validates the browser OIDC session settings. Throws a descriptive error for an
 * invalid value so the gateway can refuse to start instead of silently weakening sessions.
 */
export const resolveOidcSessionSettings = (env = process.env) => {
  const requestGroups = parseBoolean(
    env.VELVET_OIDC_GROUPS_SCOPE,
    true,
    'VELVET_OIDC_GROUPS_SCOPE'
  );
  const requestOfflineAccess = parseBoolean(
    env.VELVET_OIDC_OFFLINE_ACCESS,
    true,
    'VELVET_OIDC_OFFLINE_ACCESS'
  );
  const recheckMinutes = parseWholeNumber(
    env.VELVET_OIDC_RECHECK_MINUTES,
    DEFAULT_RECHECK_MINUTES,
    { min: MIN_RECHECK_MINUTES, max: MAX_RECHECK_MINUTES },
    'VELVET_OIDC_RECHECK_MINUTES'
  );
  const sessionMaxAgeHours = parseWholeNumber(
    env.VELVET_SESSION_MAX_AGE_HOURS,
    DEFAULT_SESSION_MAX_AGE_HOURS,
    { min: MIN_SESSION_MAX_AGE_HOURS, max: MAX_SESSION_MAX_AGE_HOURS },
    'VELVET_SESSION_MAX_AGE_HOURS'
  );

  const scopes = [
    ...BASE_SCOPES,
    ...(requestGroups ? ['groups'] : []),
    ...(requestOfflineAccess ? ['offline_access'] : []),
  ];
  const recheckIntervalMs = recheckMinutes * 60 * 1000;

  return {
    scope: scopes.join(' '),
    requestGroups,
    requestOfflineAccess,
    recheckMinutes,
    recheckIntervalMs,
    // A failed re-check keeps the session for one more interval before it fails closed.
    recheckGraceMs: recheckIntervalMs,
    sessionMaxAgeHours,
    sessionMaxAgeMs: sessionMaxAgeHours * 60 * 60 * 1000,
    minimumRefreshLifetimeSeconds: recheckMinutes * 60 + REFRESH_LIFETIME_MARGIN_SECONDS,
  };
};
