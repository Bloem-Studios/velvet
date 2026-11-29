import { beforeEach, describe, expect, it, vi } from 'vitest';

import { clearLoginAttempt, readRecentLoginAttempt, recordLoginAttempt } from '../loginAttempt';

describe('login attempt lifecycle', () => {
  beforeEach(() => window.sessionStorage.clear());

  it('records and clears an in-flight attempt', () => {
    recordLoginAttempt('/admin');
    expect(readRecentLoginAttempt('/admin')).toBe(true);
    clearLoginAttempt();
    expect(readRecentLoginAttempt('/admin')).toBe(false);
  });

  it('does not accept a future timestamp as a recent attempt', () => {
    vi.spyOn(Date, 'now').mockReturnValue(1_000);
    window.sessionStorage.setItem(
      'velvet.auth.login-attempt',
      JSON.stringify({ returnTo: '/admin', attemptedAt: 2_000 })
    );
    expect(readRecentLoginAttempt('/admin')).toBe(false);
    vi.restoreAllMocks();
  });
});
