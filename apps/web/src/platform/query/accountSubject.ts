import type { SessionUser } from './sessionAuthQueryOptions';

// The identity is used exactly as the session gives it (Core compares it byte for byte); a
// blank value names nothing.
const nonEmpty = (value: unknown): string | null =>
  typeof value === 'string' && value.trim() ? value : null;

/**
 * The account a session user is, as one string that never names two accounts. OIDC subjects
 * are unique only per issuer, so an OIDC account is `oidc\0<issuer>\0<sub>` (the form Velvet
 * Core uses). A device-token user is `device\0<id>`. A session signed in before the gateway
 * recorded issuers is `oidc\0\0<sub>`: it matches no issuer-qualified account, and signing in
 * again moves it to its qualified one. Auth-disabled development sessions have no account.
 */
export const accountSubject = (user: SessionUser | null | undefined): string | null => {
  if (!user || user.authDisabled === true) return null;
  if (nonEmpty(user.tokenId)) {
    const id = nonEmpty(user.id);
    return id ? `device\0${id}` : null;
  }
  const sub = nonEmpty(user.sub) ?? nonEmpty(user.profile?.sub) ?? nonEmpty(user.id);
  if (!sub) return null;
  return `oidc\0${nonEmpty(user.issuer) ?? ''}\0${sub}`;
};

/**
 * The account Velvet Core names a session by, as the gateway computed it from the access token
 * it forwards (`accountPin` on /auth/user). Settings requests send it as expectedAccount; it is
 * never derived in the browser, whose session issuer and subject can differ from the token's.
 * Null when the session has none.
 */
export const accountPin = (user: SessionUser | null | undefined): string | null =>
  user &&
  user.authDisabled !== true &&
  typeof user.accountPin === 'string' &&
  /^[a-f0-9]{64}$/.test(user.accountPin)
    ? user.accountPin
    : null;
