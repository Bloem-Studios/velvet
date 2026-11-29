import { hasVelvetAdministratorClaim } from './adminAccessClaims.js';

export const hasAdminAccess = (user: unknown): boolean => {
  if (typeof user !== 'object' || user === null) return false;
  if ('authDisabled' in user && user.authDisabled === true) return true;
  return hasVelvetAdministratorClaim(user);
};

const containsAuthority = (value: unknown, authority: string): boolean => {
  if (typeof value === 'string') return value.split(/[\s,]+/).includes(authority);
  return Array.isArray(value) && value.some((item) => containsAuthority(item, authority));
};

const recordHasAuthority = (value: unknown, authority: string): boolean => {
  if (typeof value !== 'object' || value === null) return false;
  const record = value as Record<string, unknown>;
  return (
    containsAuthority(record.scope, authority) ||
    containsAuthority(record.scp, authority) ||
    containsAuthority(record.permissions, authority) ||
    containsAuthority(record.authorities, authority)
  );
};

export const hasMediaDownloadAccess = (user: unknown): boolean =>
  hasAdminAccess(user) ||
  recordHasAuthority(user, 'media:download') ||
  (typeof user === 'object' &&
    user !== null &&
    recordHasAuthority((user as Record<string, unknown>).profile, 'media:download'));
