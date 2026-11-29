import { beforeEach, describe, expect, it, vi } from 'vitest';

// These tests are about preference sync on a deployment without a personalization PIN, where the
// device-local lock (tested in personalizationLock.test.ts) shows the stored mode.
vi.mock('../personalizationLock', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../personalizationLock')>()),
  shownMode: (_digest: string | null, stored: string) => stored,
}));

const session = vi.hoisted(() => ({
  user: null as { id: string; sub: string; issuer: string } | null,
}));

vi.mock('../../platform/query/sessionAuthQueryOptions', () => ({
  getAuthenticatedSessionUser: async () => session.user,
}));
vi.mock('../../platform/velvet/userDataCapability', () => ({
  readUserDataCapability: async () => true,
}));
vi.mock(
  '../../platform/velvet/accountCollectionsSdk',
  () => import('../../test/accountCollectionsFake')
);

import * as core from '../../test/accountCollectionsFake';
import { accountStorageKey } from '../../modules/user-data/accountBuckets';
import {
  inUserDataHome,
  resetUserDataHome,
  resolveUserDataHome,
} from '../../modules/user-data/userDataHome';
import { observeOfflineAccount } from '../../modules/user-data/accountSync';
import { accountPin, accountSubject } from '../../platform/query/accountSubject';
import {
  getUserPreferences,
  loadPreferencesFromCore,
  migratePreferencesToCore,
  readUserPreferences,
  setUserPreferences,
} from '../userPreferences';

// As SessionAuthProvider does, the session's (issuer-qualified) account is observed, so its
// settings requests can name it.
const signIn = async () => {
  // The account pin the gateway serves on /auth/user for the session's access token.
  session.user = {
    id: 'alice',
    sub: 'alice-sub',
    issuer: 'https://issuer.example',
    accountPin: 'a'.repeat(64),
  };
  observeOfflineAccount(accountSubject(session.user), accountPin(session.user));
  await resolveUserDataHome();
};

describe('preferences of a signed-in account', () => {
  beforeEach(async () => {
    localStorage.clear();
    sessionStorage.clear();
    core.coreCollections.reset();
    resetUserDataHome();
    vi.clearAllMocks();
    session.user = null;
    observeOfflineAccount(null);
    await resolveUserDataHome();
  });

  it('are saved only through Velvet Core when Core holds user data', async () => {
    await signIn();

    setUserPreferences({ recommendationMode: 'account' });

    expect(getUserPreferences().recommendationMode).toBe('account');
    await vi.waitFor(() =>
      expect(core.coreCollections.state.settings.preferences?.value).toMatchObject({
        recommendationMode: 'account',
      })
    );
    expect(localStorage.getItem('userPreferences')).toBeNull();
    expect(localStorage.getItem(accountStorageKey('userPreferences'))).toBeNull();
  });

  it('are loaded from Core over the ones this browser shows', async () => {
    localStorage.setItem('userPreferences', JSON.stringify({ recommendationMode: 'local' }));
    await signIn();
    // Core is this account's home: until Core is read its preferences are not known, and this
    // browser's copy does not stand in for them.
    expect(readUserPreferences()).toBeNull();
    expect(getUserPreferences().recommendationMode).toBe('off');
    await core.putUserSettings('preferences', { recommendationMode: 'account', updatedAt: 1 });

    const loaded = await loadPreferencesFromCore();

    expect(loaded.recommendationMode).toBe('account');
    expect(getUserPreferences().recommendationMode).toBe('account');
  });

  it('keeps established Core preferences when a different collection falls back', async () => {
    await signIn();
    await core.putUserSettings('preferences', { recommendationMode: 'account', updatedAt: 1 });
    await loadPreferencesFromCore();
    localStorage.setItem(
      accountStorageKey('userPreferences'),
      JSON.stringify({ recommendationMode: 'local' })
    );

    const { VelvetSdkError } = await import('../../platform/velvet/sdkTransport');
    expect(
      await inUserDataHome(
        () => {
          throw new VelvetSdkError('Favorites are unavailable.', 'command_forbidden', {
            status: 403,
            method: 'GET',
          });
        },
        () => 'browser'
      )
    ).toBe('browser');

    expect(getUserPreferences().recommendationMode).toBe('account');
  });

  it('seed Core from this browser once, unless personalization is off', async () => {
    localStorage.setItem('userPreferences', JSON.stringify({ recommendationMode: 'off' }));
    await signIn();
    expect(await migratePreferencesToCore()).toBe(false);
    expect(core.coreCollections.state.settings.preferences).toBeUndefined();

    localStorage.setItem('userPreferences', JSON.stringify({ recommendationMode: 'local' }));
    expect(await migratePreferencesToCore()).toBe(true);
    expect(core.coreCollections.state.settings.preferences?.value).toMatchObject({
      recommendationMode: 'local',
    });
    expect(await migratePreferencesToCore()).toBe(false);
  });

  it('stay in the account’s own browser bucket when Core holds no user data', async () => {
    await signIn();
    core.coreCollections.failWith('user_data_unavailable');
    setUserPreferences({ recommendationMode: 'local' });

    await vi.waitFor(() =>
      expect(
        JSON.parse(localStorage.getItem(accountStorageKey('userPreferences')) ?? '{}')
      ).toMatchObject({
        recommendationMode: 'local',
      })
    );
    expect(localStorage.getItem('userPreferences')).toBeNull();
  });
});
