import { describe, expect, it } from 'vitest';

import fixture from '../../platform/velvet/fixtures/account-pin-cases.json';
import { accountPinFromAccessToken, sessionUserWithAccountPin } from '../account-pin.js';

// Velvet Core tests the same cases (internal/httpapi TestAccountPinCasesNameTheAccountCoreVerifies):
// the gateway's pin must be the account Core verifies for the very token it forwards.
const token = (claims) =>
  `${Buffer.from('{"alg":"RS256","typ":"at+jwt"}').toString('base64url')}.${Buffer.from(
    claims,
    'utf8'
  ).toString('base64url')}.signature`;

describe('account pins', () => {
  it.each(fixture.cases)('names the account Core names: $name', ({ claims, accountPin }) => {
    expect(accountPinFromAccessToken(token(claims))).toBe(accountPin);
  });

  it('names no account for a token that is not a JWT', () => {
    expect(accountPinFromAccessToken('opaque-token')).toBeNull();
    expect(accountPinFromAccessToken(undefined)).toBeNull();
    expect(accountPinFromAccessToken('a.not-base64-json.c')).toBeNull();
  });

  it('takes the pin from the access token, not from the session discovery issuer or userinfo', () => {
    const [plain] = fixture.cases;
    const user = { id: 'userinfo-subject', issuer: 'https://id.example/', name: 'Alice' };
    const shown = sessionUserWithAccountPin(user, {
      tokens: { access_token: token(plain.claims) },
    });
    expect(shown).toEqual({ ...user, accountPin: plain.accountPin });
  });

  it('follows a refreshed access token', () => {
    const [plain, slash] = fixture.cases;
    const session = { tokens: { access_token: token(plain.claims) } };
    const user = { id: 'alice' };
    expect(sessionUserWithAccountPin(user, session).accountPin).toBe(plain.accountPin);
    session.tokens.access_token = token(slash.claims);
    expect(sessionUserWithAccountPin(user, session).accountPin).toBe(slash.accountPin);
  });

  it('gives device-token users and sessions without a usable token no pin', () => {
    const [plain] = fixture.cases;
    const session = { tokens: { access_token: token(plain.claims) } };
    expect(sessionUserWithAccountPin({ id: 'tv', tokenId: 'device-1' }, session)).toEqual({
      id: 'tv',
      tokenId: 'device-1',
    });
    expect(sessionUserWithAccountPin({ id: 'alice', accountPin: 'stale' }, {})).toEqual({
      id: 'alice',
    });
  });
});
