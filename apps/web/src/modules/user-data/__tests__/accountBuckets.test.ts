import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { SessionUser } from '../../../platform/query/sessionAuthQueryOptions';

const session = vi.hoisted(() => ({ user: null as SessionUser | null }));

vi.mock('../../../platform/query/sessionAuthQueryOptions', () => ({
  getAuthenticatedSessionUser: async () => session.user,
}));

const { lastAccountDigest, publishAccountChange, resolveAccountDigest } = await import(
  '../accountBuckets'
);

const digestFor = async (user: SessionUser | null) => {
  session.user = user;
  return resolveAccountDigest();
};

const sha256Prefix = async (value: string) => {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value));
  return Array.from(new Uint8Array(digest).slice(0, 16), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('');
};

const oidcUser = (sub: string, issuer?: string): SessionUser => ({
  id: sub,
  email: '',
  name: sub,
  profile: { sub },
  ...(issuer ? { issuer } : {}),
});

describe('account buckets', () => {
  beforeEach(() => {
    session.user = null;
  });

  it('keeps signed-out use in the base bucket', async () => {
    await expect(digestFor(null)).resolves.toBeNull();
  });

  it('names an OIDC account by its issuer-qualified subject, as Velvet Core does', async () => {
    const digest = await digestFor(oidcUser('viewer', 'https://idp.example'));
    expect(digest).toBe(await sha256Prefix('oidc\0https://idp.example\0viewer'));
    await expect(digestFor(oidcUser('viewer', 'https://idp.example'))).resolves.toBe(digest);
  });

  it('gives the same subject from different issuers different buckets', async () => {
    const first = await digestFor(oidcUser('shared-sub', 'https://one.example'));
    const second = await digestFor(oidcUser('shared-sub', 'https://two.example'));
    expect(first).not.toBeNull();
    expect(second).not.toBeNull();
    expect(first).not.toBe(second);
  });

  it('never shares a bucket between a device user and an OIDC user with the same id', async () => {
    const device = await digestFor({ id: 'same', email: '', name: 'TV', tokenId: 'token-1' });
    const oidc = await digestFor(oidcUser('same', 'https://idp.example'));
    const legacy = await digestFor(oidcUser('same'));
    expect(device).toBe(await sha256Prefix('device\0same'));
    expect(new Set([device, oidc, legacy]).size).toBe(3);
  });

  it('forgets the previous account as soon as the signed-in account changes', async () => {
    await digestFor(oidcUser('one', 'https://idp.example'));
    expect(lastAccountDigest()).not.toBeNull();
    publishAccountChange();
    expect(lastAccountDigest()).toBeNull();
  });

  it('keeps a session signed in before issuers were recorded out of every issuer bucket', async () => {
    const legacy = await digestFor(oidcUser('viewer'));
    expect(legacy).toBe(await sha256Prefix('oidc\0\0viewer'));
    expect(legacy).not.toBe(await digestFor(oidcUser('viewer', 'https://idp.example')));
  });
});
