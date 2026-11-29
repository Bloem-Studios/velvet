import { describe, expect, it } from 'vitest';

import { resolveOidcSessionSettings } from '../oidc-session-settings.js';

describe('OIDC session settings', () => {
  it('requests groups and offline_access by default', () => {
    const settings = resolveOidcSessionSettings({});
    expect(settings.scope).toBe('openid profile email groups offline_access');
    expect(settings.recheckIntervalMs).toBe(30 * 60 * 1000);
    expect(settings.recheckGraceMs).toBe(30 * 60 * 1000);
    expect(settings.sessionMaxAgeMs).toBe(12 * 60 * 60 * 1000);
    expect(settings.minimumRefreshLifetimeSeconds).toBe(30 * 60 + 60 * 60);
  });

  it.each([
    [{ VELVET_OIDC_GROUPS_SCOPE: 'false' }, 'openid profile email offline_access'],
    [{ VELVET_OIDC_OFFLINE_ACCESS: 'false' }, 'openid profile email groups'],
    [
      { VELVET_OIDC_GROUPS_SCOPE: 'FALSE', VELVET_OIDC_OFFLINE_ACCESS: ' false ' },
      'openid profile email',
    ],
    [
      { VELVET_OIDC_GROUPS_SCOPE: 'true', VELVET_OIDC_OFFLINE_ACCESS: 'TRUE' },
      'openid profile email groups offline_access',
    ],
    [
      { VELVET_OIDC_GROUPS_SCOPE: '', VELVET_OIDC_OFFLINE_ACCESS: '' },
      'openid profile email groups offline_access',
    ],
  ])('composes the requested scope from %j', (env, scope) => {
    expect(resolveOidcSessionSettings(env).scope).toBe(scope);
  });

  it('accepts custom re-check and absolute age limits', () => {
    const settings = resolveOidcSessionSettings({
      VELVET_OIDC_RECHECK_MINUTES: '15',
      VELVET_SESSION_MAX_AGE_HOURS: '4',
    });
    expect(settings.recheckIntervalMs).toBe(15 * 60 * 1000);
    expect(settings.recheckGraceMs).toBe(15 * 60 * 1000);
    expect(settings.sessionMaxAgeMs).toBe(4 * 60 * 60 * 1000);
    expect(settings.minimumRefreshLifetimeSeconds).toBe(15 * 60 + 60 * 60);
  });

  it.each([
    [{ VELVET_OIDC_GROUPS_SCOPE: 'yes' }, 'VELVET_OIDC_GROUPS_SCOPE'],
    [{ VELVET_OIDC_OFFLINE_ACCESS: '0' }, 'VELVET_OIDC_OFFLINE_ACCESS'],
    [{ VELVET_OIDC_RECHECK_MINUTES: '2' }, 'VELVET_OIDC_RECHECK_MINUTES'],
    [{ VELVET_OIDC_RECHECK_MINUTES: '721' }, 'VELVET_OIDC_RECHECK_MINUTES'],
    [{ VELVET_OIDC_RECHECK_MINUTES: '30m' }, 'VELVET_OIDC_RECHECK_MINUTES'],
    [{ VELVET_SESSION_MAX_AGE_HOURS: '0' }, 'VELVET_SESSION_MAX_AGE_HOURS'],
    [{ VELVET_SESSION_MAX_AGE_HOURS: '25' }, 'VELVET_SESSION_MAX_AGE_HOURS'],
    [{ VELVET_SESSION_MAX_AGE_HOURS: '1.5' }, 'VELVET_SESSION_MAX_AGE_HOURS'],
  ])('rejects invalid setting %j', (env, name) => {
    expect(() => resolveOidcSessionSettings(env)).toThrow(name);
  });
});
