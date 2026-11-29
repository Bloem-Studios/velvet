import { describe, expect, it, vi } from 'vitest';

import { createOidcSessionAccessTokenRefresher } from '../oidc-session-refresh.js';

describe('OIDC session access token refresh', () => {
  it('shares the full-grant permission snapshot with a joined caller without reload', async () => {
    let releaseGrant;
    const grant = new Promise((resolve) => {
      releaseGrant = resolve;
    });
    const refreshTokenGrant = vi.fn(() => grant);
    const refresh = createOidcSessionAccessTokenRefresher({
      getOidcClient: () => ({
        discovery: async () => ({}),
        refreshTokenGrant,
        authority: 'https://identity.example',
        clientId: 'velvet',
        clientSecret: 'secret',
      }),
    });
    const requests = [0, 1].map(() => ({
      sessionID: 'shared-session',
      session: {
        user: { id: 'user-1', permissions: [] },
        tokens: { access_token: 'old-access', refresh_token: 'old-refresh' },
        save: (callback) => callback(),
      },
    }));
    const pending = requests.map((request) => refresh(request));
    releaseGrant({
      access_token: 'new-opaque-access',
      refresh_token: 'new-refresh',
      scope: 'openid media:download',
    });
    await expect(Promise.all(pending)).resolves.toEqual(['new-opaque-access', 'new-opaque-access']);
    expect(refreshTokenGrant).toHaveBeenCalledOnce();
    for (const request of requests) {
      expect(request.session.user.permissions).toEqual(['media:download']);
      expect(request.session.tokens.refresh_token).toBe('new-refresh');
    }
  });

  it('rotates and persists the browser tokens returned by the provider', async () => {
    const save = vi.fn((callback) => callback());
    const request = {
      sessionID: 'session-1',
      session: {
        user: { id: 'user-1', permissions: [] },
        tokens: {
          access_token: 'expired-access-token',
          refresh_token: 'original-refresh-token',
          expires_at: 1,
        },
        save,
      },
    };
    const configuration = { issuer: 'https://identity.example' };
    const discovery = vi.fn().mockResolvedValue(configuration);
    const refreshTokenGrant = vi.fn().mockResolvedValue({
      access_token: 'fresh-access-token',
      refresh_token: 'rotated-refresh-token',
      expires_at: 2_000,
    });
    const refresh = createOidcSessionAccessTokenRefresher({
      getOidcClient: () => ({
        discovery,
        refreshTokenGrant,
        authority: 'https://identity.example',
        clientId: 'velvet',
        clientSecret: 'secret',
      }),
    });

    await expect(refresh(request)).resolves.toBe('fresh-access-token');
    expect(refreshTokenGrant).toHaveBeenCalledWith(configuration, 'original-refresh-token');
    expect(request.session.tokens).toEqual({
      access_token: 'fresh-access-token',
      refresh_token: 'rotated-refresh-token',
      expires_at: 2_000,
    });
    expect(save).toHaveBeenCalledOnce();
  });

  it('retains the prior refresh token when the provider does not rotate it', async () => {
    const request = {
      sessionID: 'session-1',
      session: {
        user: { id: 'user-1' },
        tokens: {
          access_token: 'expired-access-token',
          refresh_token: 'original-refresh-token',
        },
        save: (callback) => callback(),
      },
    };
    const refresh = createOidcSessionAccessTokenRefresher({
      getOidcClient: () => ({
        discovery: vi.fn().mockResolvedValue({}),
        refreshTokenGrant: vi.fn().mockResolvedValue({ access_token: 'fresh-access-token' }),
        authority: 'https://identity.example',
        clientId: 'velvet',
        clientSecret: 'secret',
      }),
    });

    await expect(refresh(request)).resolves.toBe('fresh-access-token');
    expect(request.session.tokens.refresh_token).toBe('original-refresh-token');
  });
});
