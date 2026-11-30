// @vitest-environment node
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { describe, expect, it, vi } from 'vitest';

import { createOidcSessionRenewal } from '../../oidc-session-refresh.js';

// Bloem: the gateway pushes the user's name and email to Core after sign-in and after each
// successful UserInfo re-check, without waiting for it. Both points go through the renewal's
// onAccountProfile hook (beginSession at sign-in, the saved refresh afterwards).

const settings = {
  recheckIntervalMs: 60_000,
  recheckGraceMs: 60_000,
  sessionMaxAgeMs: 3_600_000,
};

const sessionRequest = () => ({
  sessionID: 'session-1',
  session: {
    user: { id: 'subject-1', name: 'Old Name', email: 'old@example.test', permissions: [] },
    tokens: { access_token: 'old-access', refresh_token: 'refresh-1' },
    oidcSession: { loginAt: 0, checkedAt: 0 },
    save: (callback) => callback(),
  },
});

const oidcClient = (fetchUserInfo) => ({
  discovery: vi.fn().mockResolvedValue({}),
  refreshTokenGrant: vi.fn().mockResolvedValue({
    access_token: 'new-access',
    refresh_token: 'refresh-2',
  }),
  fetchUserInfo,
  authority: 'https://identity.example',
  clientId: 'velvet',
  clientSecret: 'secret',
});

describe('Bloem profile push points', () => {
  it('reports the refreshed user and access token after a successful UserInfo re-check', async () => {
    const onAccountProfile = vi.fn();
    const fetchUserInfo = vi.fn().mockResolvedValue({
      sub: 'subject-1',
      name: 'New Name',
      email: 'new@example.test',
      preferred_username: 'newname',
    });
    const renewal = createOidcSessionRenewal({
      getOidcClient: () => oidcClient(fetchUserInfo),
      settings,
      now: () => 120_000,
      onAccountProfile,
    });
    const request = sessionRequest();
    await expect(renewal.recheckSession(request)).resolves.toBe('active');
    expect(onAccountProfile).toHaveBeenCalledOnce();
    const [user, accessToken] = onAccountProfile.mock.calls[0];
    expect(accessToken).toBe('new-access');
    expect(user).toMatchObject({
      id: 'subject-1',
      name: 'New Name',
      email: 'new@example.test',
      profile: { preferred_username: 'newname' },
    });
  });

  it('pushes nothing when UserInfo fails or names another subject', async () => {
    for (const fetchUserInfo of [
      vi.fn().mockRejectedValue(new Error('userinfo down')),
      vi.fn().mockResolvedValue({ sub: 'subject-2', name: 'Someone Else' }),
    ]) {
      const onAccountProfile = vi.fn();
      const renewal = createOidcSessionRenewal({
        getOidcClient: () => oidcClient(fetchUserInfo),
        settings,
        now: () => 120_000,
        onAccountProfile,
      });
      await renewal.recheckSession(sessionRequest());
      expect(onAccountProfile).not.toHaveBeenCalled();
    }
  });

  it('keeps the session when the push callback throws', async () => {
    const renewal = createOidcSessionRenewal({
      getOidcClient: () =>
        oidcClient(vi.fn().mockResolvedValue({ sub: 'subject-1', name: 'New Name' })),
      settings,
      now: () => 120_000,
      onAccountProfile: () => {
        throw new Error('push failed');
      },
    });
    await expect(renewal.recheckSession(sessionRequest())).resolves.toBe('active');
  });

  it('reports the signed-in user and access token when a session begins', () => {
    const onAccountProfile = vi.fn();
    const renewal = createOidcSessionRenewal({
      getOidcClient: () => null,
      settings,
      onAccountProfile,
    });
    const session = { user: { id: 'subject-1', name: 'Ada', email: 'ada@example.test' } };
    renewal.beginSession(session, { access_token: 'access-1', refresh_token: 'refresh-1' });
    expect(onAccountProfile).toHaveBeenCalledExactlyOnceWith(session.user, 'access-1');
  });

  it('begins the session when the push callback throws', () => {
    const renewal = createOidcSessionRenewal({
      getOidcClient: () => null,
      settings,
      onAccountProfile: () => {
        throw new Error('push failed');
      },
    });
    const session = { user: { id: 'subject-1' } };
    expect(renewal.beginSession(session, { access_token: 'access-1' })).toBe('absolute-age');
    expect(session.oidcSession).toBeDefined();
  });

  it('server.js wires the push into the renewal once, never awaited, after sign-in stores the user', () => {
    const serverSource = fs.readFileSync(
      path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../server.js'),
      'utf8'
    );
    expect(serverSource.match(/pushAccountProfile\(/g) ?? []).toHaveLength(1);
    expect(serverSource).toMatch(
      /onAccountProfile: \(user, accessToken\) =>\s*void pushAccountProfile\(\{ baseUrl: VELVET_SERVER_URL, accessToken, user, logger \}\)/
    );
    // The OIDC callback stores the user and tokens before beginSession reports them.
    const callback = serverSource.slice(serverSource.indexOf("app.get('/auth/callback'"));
    const begin = callback.indexOf('oidcSessionRenewal.beginSession(req.session, tokens)');
    expect(begin).toBeGreaterThan(-1);
    expect(callback.indexOf('req.session.user = {')).toBeGreaterThan(-1);
    expect(callback.indexOf('req.session.user = {')).toBeLessThan(begin);
    expect(callback.indexOf('req.session.tokens = {')).toBeLessThan(begin);
  });
});
