import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { queryClient } from '../../../platform/query/client';
import { queryKeys } from '../../../platform/query/keys';
import { readUserDataCapability } from '../../../platform/velvet/userDataCapability';
import { listEntityFavorites } from '../../../platform/velvet/accountCollectionsSdk';
import { accountStorageKey, resolveAccountDigest } from '../accountBuckets';
import { inUserDataHome, resetUserDataHome } from '../userDataHome';

beforeEach(() => {
  localStorage.clear();
  queryClient.clear();
  resetUserDataHome();
  vi.stubGlobal('crypto', webcrypto);
});
afterEach(() => {
  queryClient.clear();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it.each([false, true])(
  'falls back after an SDK capability rejection only for the same account (changed=%s)',
  async (changeAccount) => {
    let account = 'alice';
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(input instanceof Request ? input.url : String(input), location.origin);
      if (url.pathname === '/auth/user')
        return Response.json({
          authenticated: true,
          user: { id: account, sub: account, issuer: 'https://auth.test' },
        });
      if (url.pathname === '/api/v1/system/info')
        return Response.json({ userData: { available: true, enabled: true } });
      if (url.pathname === '/api/v1/favorites/performers') {
        if (changeAccount) {
          account = 'bob';
          queryClient.removeQueries({ queryKey: queryKeys.session() });
        }
        return Response.json(
          { error: { code: 'user_data_unavailable', message: 'User data unavailable.' } },
          { status: 503 }
        );
      }
      throw new Error('Unexpected request ' + url.pathname);
    });
    const alice = await resolveAccountDigest();
    localStorage.setItem(accountStorageKey('favorites', alice), '["retained-favorite"]');
    const browserRead = vi.fn(({ account }: { account: string | null }) =>
      localStorage.getItem(accountStorageKey('favorites', account))
    );
    const result = inUserDataHome(
      async () => JSON.stringify(await listEntityFavorites('performers')),
      browserRead
    );
    if (changeAccount) {
      await expect(result).rejects.toMatchObject({ code: 'user_data_context_changed' });
      expect(browserRead).not.toHaveBeenCalled();
    } else {
      await expect(result).resolves.toBe('["retained-favorite"]');
      expect(browserRead).toHaveBeenCalledTimes(1);
      await expect(readUserDataCapability()).resolves.toBe(true);
    }
  }
);
