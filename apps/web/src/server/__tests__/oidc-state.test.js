import { describe, expect, it } from 'vitest';

import { consumeOidcLoginState, rememberOidcLoginState } from '../oidc-state.js';

describe('OIDC login state tracking', () => {
  it('keeps earlier login states valid when a newer login starts in the same session', () => {
    const session = {};

    rememberOidcLoginState(session, {
      state: 'first-state',
      nonce: 'first-nonce',
      returnTo: '/first',
    });
    rememberOidcLoginState(session, {
      state: 'second-state',
      nonce: 'second-nonce',
      returnTo: '/second',
    });

    expect(consumeOidcLoginState(session, 'first-state')).toEqual({
      state: 'first-state',
      nonce: 'first-nonce',
      returnTo: '/first',
    });
    expect(consumeOidcLoginState(session, 'first-state')).toBeNull();
    expect(consumeOidcLoginState(session, 'second-state')).toEqual({
      state: 'second-state',
      nonce: 'second-nonce',
      returnTo: '/second',
    });
  });
});
