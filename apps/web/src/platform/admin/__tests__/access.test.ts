import { describe, expect, it } from 'vitest';

import { hasAdminAccess, hasMediaDownloadAccess } from '../access';

describe('hasAdminAccess', () => {
  it('treats an auth-disabled local install as owner-admin', () => {
    expect(hasAdminAccess({ id: 'anonymous', authDisabled: true })).toBe(true);
  });

  it.each([
    { id: '1', roles: ['user', 'admin'] },
    { id: '1', profile: { roles: [' admin '] } },
    { id: '1', profile: { realm_access: { roles: ['admin'] } } },
  ])('recognizes supported OIDC administrator claims', (user) => {
    expect(hasAdminAccess(user)).toBe(true);
  });

  it('does not treat provider groups or another client role as Velvet administrator', () => {
    expect(hasAdminAccess({ id: '1', groups: ['/users', '/administrators'] })).toBe(false);
    expect(
      hasAdminAccess({
        id: '1',
        profile: { resource_access: { other_app: { roles: ['admin'] } } },
      })
    ).toBe(false);
  });

  it('does not grant access merely because a user is authenticated', () => {
    expect(hasAdminAccess({ id: '1', email: 'viewer@example.com' })).toBe(false);
  });
});

describe('hasMediaDownloadAccess', () => {
  it('recognizes explicit media download authority without requiring admin', () => {
    expect(hasMediaDownloadAccess({ id: '1', scope: 'openid media:download profile' })).toBe(true);
    expect(
      hasMediaDownloadAccess({ id: '1', permissions: ['catalog:read', 'media:download'] })
    ).toBe(true);
  });

  it('does not grant download access to an ordinary catalog user', () => {
    expect(hasMediaDownloadAccess({ id: '1', scope: 'openid profile' })).toBe(false);
  });
});
