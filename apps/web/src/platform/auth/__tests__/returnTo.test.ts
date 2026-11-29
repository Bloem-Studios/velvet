import { describe, expect, it } from 'vitest';

import { sanitizeBrowserReturnTo } from '../returnTo';

describe('sanitizeBrowserReturnTo', () => {
  it('keeps normalized application-relative destinations', () => {
    expect(sanitizeBrowserReturnTo('/admin?tab=activity#latest')).toBe(
      '/admin?tab=activity#latest'
    );
  });

  it.each([
    'https://evil.test',
    '//evil.test',
    '/\\evil.test',
    '/%5cevil.test',
    '/login',
    '/login/',
    '/auth',
    '/auth/login',
    '/safe\u0000path',
  ])('rejects unsafe or recursive destination %s', (value) => {
    expect(sanitizeBrowserReturnTo(value)).toBe('/');
  });
});
