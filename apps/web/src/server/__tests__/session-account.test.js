// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';

import { accountPinFromAccessToken } from '../account-pin.js';
import { createSessionAccounts } from '../session-account.js';

const ACCOUNT = '45945dcbdc05a69435ad1835b8ca551c55b08cb238737a0025ace544537ce64e';

const jwt = (claims) =>
  `${Buffer.from('{"alg":"none"}').toString('base64url')}.${Buffer.from(JSON.stringify(claims)).toString('base64url')}.sig`;

describe('session accounts', () => {
  it('asks Core once per access token for the session user’s principal digest', async () => {
    const fetchImpl = vi.fn(async (url, init) => {
      expect(new URL(String(url)).pathname).toBe('/api/v1/client-policy');
      expect(init.headers).toMatchObject({
        Authorization: 'Bearer token-one',
        'Velvet-API-Version': 'v1',
      });
      return Response.json({ accountId: ACCOUNT, capabilities: {} });
    });
    const accounts = createSessionAccounts({ baseUrl: 'http://velvet-server:8080', fetchImpl });
    const session = { tokens: { access_token: 'token-one' } };
    expect(await accounts.accountIdFor(session)).toBe(ACCOUNT);
    expect(await accounts.accountIdFor(session)).toBe(ACCOUNT);
    expect(fetchImpl).toHaveBeenCalledTimes(1);
    // The cache holds no token, only a fingerprint of it.
    expect(JSON.stringify(session.velvetAccount)).not.toContain('token-one');
    // A refreshed or different token is asked about again.
    session.tokens.access_token = 'token-two';
    fetchImpl.mockImplementation(async () => Response.json({ accountId: 'e'.repeat(64) }));
    expect(await accounts.accountIdFor(session)).toBe('e'.repeat(64));
    expect(fetchImpl).toHaveBeenCalledTimes(2);
  });

  it('answers no account when there is no token, Core refuses, or the answer is malformed', async () => {
    for (const answer of [
      () => new Response('{}', { status: 401 }),
      () => Response.json({ accountId: 'not-a-digest' }),
      () => Response.json({}),
      () => {
        throw new Error('network down');
      },
    ]) {
      const accounts = createSessionAccounts({
        baseUrl: 'http://velvet-server:8080',
        fetchImpl: vi.fn(async () => answer()),
      });
      expect(await accounts.accountIdFor({ tokens: { access_token: 'token' } })).toBeNull();
    }
    const accounts = createSessionAccounts({
      baseUrl: 'http://velvet-server:8080',
      fetchImpl: vi.fn(),
    });
    expect(await accounts.accountIdFor(null)).toBeNull();
    expect(await accounts.accountIdFor({ tokens: {} })).toBeNull();
  });

  // The shared test vector: for iss https://issuer.example and sub user-123, Core's principal
  // digest (the lookup bucket and the device-credential accountId) is sha256 of
  // "oidc_user\0iss\0sub". The account pin is a different value, sha256 of "oidc\0iss\0sub", so
  // the gateway asks Core for the digest instead of deriving it from the token.
  it('gives up on a slow Core within about a second, so a Hub or DeoVR request is not held', async () => {
    // A Core that never answers until the request is aborted.
    const fetchImpl = vi.fn(
      (_url, init) =>
        new Promise((_resolve, reject) => {
          init.signal.addEventListener('abort', () => reject(init.signal.reason));
        })
    );
    const accounts = createSessionAccounts({ baseUrl: 'http://velvet-server:8080', fetchImpl });
    const started = Date.now();
    expect(await accounts.accountIdFor({ tokens: { access_token: 'token-one' } })).toBeNull();
    expect(Date.now() - started).toBeLessThan(1_500);
  });

  it('does not mistake the account pin for Core’s principal digest', () => {
    const token = jwt({ iss: 'https://issuer.example', sub: 'user-123' });
    expect(accountPinFromAccessToken(token)).toBe(
      '227465e29733a06dbc83b0791d239ef17f7ecb911932c0446c03006b5b3edb0a'
    );
    expect(accountPinFromAccessToken(token)).not.toBe(ACCOUNT);
  });
});
