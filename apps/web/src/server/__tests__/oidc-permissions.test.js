import { describe, expect, it } from 'vitest';

import { extractSessionPermissions } from '../oidc-permissions.js';

const token = (payload) =>
  `header.${Buffer.from(JSON.stringify(payload)).toString('base64url')}.signature`;

describe('OIDC session permissions', () => {
  it('preserves only the trusted download authority from verified token results', () => {
    expect(
      extractSessionPermissions({
        scope: 'openid profile',
        access_token: token({ permissions: ['catalog:read', 'media:download', 'admin'] }),
      })
    ).toEqual(['media:download']);
  });

  it('accepts standard scope and scp claim shapes', () => {
    expect(
      extractSessionPermissions({
        id_token: token({ scp: ['openid', 'media:download'] }),
      })
    ).toEqual(['media:download']);
  });

  it('fails closed for opaque or malformed token payloads', () => {
    expect(extractSessionPermissions({ access_token: 'opaque-token' })).toEqual([]);
  });
});
