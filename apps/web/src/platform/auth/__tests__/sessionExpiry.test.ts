import { afterEach, describe, expect, it, vi } from 'vitest';

import { installSessionExpiryFetchGuard } from '../sessionExpiry';

describe('expired browser session handling', () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it('signs out when the gateway marks a final unauthorized response', async () => {
    const logout = vi.fn();
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response(null, {
        status: 401,
        headers: { 'X-Velvet-Session-Expired': 'true' },
      })
    );
    installSessionExpiryFetchGuard({ logout });

    await globalThis.fetch('/api/v1/libraries');

    expect(logout).toHaveBeenCalledOnce();
  });

  it('signs out when an ended session is marked on a successful response', async () => {
    // The gateway can end a session (failed provider re-check, absolute age) on a route that does
    // not require authentication; that response is still a 200.
    const logout = vi.fn();
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response('{}', {
        status: 200,
        headers: { 'X-Velvet-Session-Expired': 'true' },
      })
    );
    installSessionExpiryFetchGuard({ logout });

    await globalThis.fetch('/api/config');

    expect(logout).toHaveBeenCalledOnce();
  });

  it('does not log out for unrelated unauthorized responses', async () => {
    const logout = vi.fn();
    globalThis.fetch = vi.fn().mockResolvedValue(new Response(null, { status: 401 }));
    installSessionExpiryFetchGuard({ logout });

    await globalThis.fetch('/api/v1/libraries');

    expect(logout).not.toHaveBeenCalled();
  });
});
