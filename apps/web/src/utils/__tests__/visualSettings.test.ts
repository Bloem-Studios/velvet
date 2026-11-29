import { describe, it, expect, vi, beforeEach } from 'vitest';

// The session, Core's user-data capability, and Core's account collections are faked so
// no real network calls are made during unit tests.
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

import {
  DEFAULT_VISUAL_SETTINGS,
  getVisualSettingsFromLocalStorage,
  saveVisualSettingsToLocalStorage,
  getVisualSettingsSync,
  loadVisualSettings,
  saveVisualSettings,
  migrateVisualSettingsToCore,
} from '../visualSettings';
import * as core from '../../test/accountCollectionsFake';
import { accountStorageKey, resolveAccountDigest } from '../../modules/user-data/accountBuckets';
import { resetUserDataHome } from '../../modules/user-data/userDataHome';
import { observeOfflineAccount } from '../../modules/user-data/accountSync';
import { accountPin, accountSubject } from '../../platform/query/accountSubject';

// As SessionAuthProvider does, the session's account is observed when it changes.
const signIn = async () => {
  // The account pin the gateway serves on /auth/user for the session's access token.
  session.user = {
    id: 'alice',
    sub: 'alice-sub',
    issuer: 'https://issuer.example',
    accountPin: 'a'.repeat(64),
  };
  observeOfflineAccount(accountSubject(session.user), accountPin(session.user));
  await resolveAccountDigest();
};

const signOut = async () => {
  session.user = null;
  observeOfflineAccount(null);
  core.coreCollections.reset();
  resetUserDataHome();
  vi.clearAllMocks();
  await resolveAccountDigest();
};

const createStorageMock = () => {
  let store: Record<string, string> = {};

  return {
    getItem: (key: string) => store[key] ?? null,
    setItem: (key: string, value: string) => {
      store[key] = String(value);
    },
    removeItem: (key: string) => {
      delete store[key];
    },
    clear: () => {
      store = {};
    },
  };
};

vi.stubGlobal('localStorage', createStorageMock());
vi.stubGlobal('sessionStorage', createStorageMock());

function clearStorage() {
  localStorage.clear();
  sessionStorage.clear();
}

const excluded = {
  studios: [{ id: 'studio-1', name: 'Studio One' }],
  performers: [{ id: 'performer-1', name: 'Performer One' }],
  tags: [{ id: 'tag-1', name: 'Tag One' }],
};

describe('DEFAULT_VISUAL_SETTINGS', () => {
  it('defaults to medium vidstack thumbnails with previews, no blur and no filters', () => {
    expect(DEFAULT_VISUAL_SETTINGS).toMatchObject({
      thumbnailSize: 'medium',
      videoPreviewEnabled: true,
      blurImagesEnabled: false,
      contentCategory: 'all',
      vrFilter: 'all',
      videoPlayerType: 'vidstack',
      excludedEntities: { scenes: [], studios: [], performers: [], tags: [] },
    });
    expect(typeof DEFAULT_VISUAL_SETTINGS.updatedAt).toBe('number');
  });
});

describe('getVisualSettingsFromLocalStorage', () => {
  beforeEach(clearStorage);

  it('returns defaults with a fresh updatedAt when localStorage is empty', () => {
    const before = Date.now();
    const settings = getVisualSettingsFromLocalStorage();
    const updatedAt = settings.updatedAt;
    expect(settings).toMatchObject({
      ...DEFAULT_VISUAL_SETTINGS,
      updatedAt: expect.any(Number),
      excludedEntities: expect.anything(),
    });
    expect(updatedAt).toBeGreaterThanOrEqual(before);
    expect(updatedAt).toBeLessThanOrEqual(Date.now());
  });

  it.each([
    ['motionPreference', 'allow', 'motionPreference', 'allow'],
    ['motionPreference (invalid)', 'unknown', 'motionPreference', 'device'],
    ['thumbnailSize', 'large', 'thumbnailSize', 'large'],
    ['videoPreviewEnabled', 'false', 'videoPreviewEnabled', false],
    ['blurImagesEnabled', 'true', 'blurImagesEnabled', true],
    ['contentCategory', 'gay', 'contentCategory', 'gay'],
    ['contentFilter (legacy)', 'straight', 'contentCategory', 'straight'],
    ['vrFilter', 'vr-only', 'vrFilter', 'vr-only'],
    ['videoPlayerType', 'vidstack', 'videoPlayerType', 'vidstack'],
    ['videoPlayerType (invalid)', 'legacy-player', 'videoPlayerType', 'vidstack'],
    ['excludedEntities', JSON.stringify(excluded), 'excludedEntities', { scenes: [], ...excluded }],
  ])('reads %s', (key, stored, field, expected) => {
    localStorage.setItem(key.split(' ')[0], stored);
    expect(getVisualSettingsFromLocalStorage()[field as 'thumbnailSize']).toEqual(expected);
  });
});

describe('saveVisualSettingsToLocalStorage', () => {
  beforeEach(clearStorage);

  it('keeps motion usable in its own account bucket when browser storage is blocked', () => {
    const deny = () => {
      throw new DOMException('Storage is disabled', 'SecurityError');
    };
    const read = vi.spyOn(localStorage, 'getItem').mockImplementation(deny);
    const write = vi.spyOn(localStorage, 'setItem').mockImplementation(deny);
    try {
      saveVisualSettingsToLocalStorage({ motionPreference: 'reduce' }, 'blocked-storage-account');
      expect(getVisualSettingsFromLocalStorage('blocked-storage-account').motionPreference).toBe(
        'reduce'
      );
      expect(getVisualSettingsFromLocalStorage('other-account').motionPreference).toBe('device');
    } finally {
      read.mockRestore();
      write.mockRestore();
    }
  });

  it.each([
    [{ motionPreference: 'reduce' }, 'motionPreference', 'reduce'],
    [{ thumbnailSize: 'small' }, 'thumbnailSize', 'small'],
    [{ videoPreviewEnabled: false }, 'videoPreviewEnabled', 'false'],
    [{ blurImagesEnabled: true }, 'blurImagesEnabled', 'true'],
    [{ contentCategory: 'straight' }, 'contentCategory', 'straight'],
    [{ vrFilter: 'no-vr' }, 'vrFilter', 'no-vr'],
    [{ videoPlayerType: 'vidstack' }, 'videoPlayerType', 'vidstack'],
  ] as const)('saves %o', (partial, key, expected) => {
    saveVisualSettingsToLocalStorage(partial);
    expect(localStorage.getItem(key)).toBe(expected);
  });

  it('saves excluded entities as JSON', () => {
    saveVisualSettingsToLocalStorage({ excludedEntities: excluded } as any);
    expect(JSON.parse(localStorage.getItem('excludedEntities')!)).toEqual({
      scenes: [],
      ...excluded,
    });
  });

  it('removes the legacy contentFilter key and leaves other keys alone', () => {
    localStorage.setItem('contentFilter', 'gay');
    localStorage.setItem('thumbnailSize', 'large');
    saveVisualSettingsToLocalStorage({ contentCategory: 'straight' });
    expect(localStorage.getItem('contentFilter')).toBeNull();
    expect(localStorage.getItem('thumbnailSize')).toBe('large');
  });

  it('writes nothing for empty or undefined values', () => {
    expect(() => saveVisualSettingsToLocalStorage({})).not.toThrow();
    saveVisualSettingsToLocalStorage({ thumbnailSize: undefined });
    expect(localStorage.getItem('thumbnailSize')).toBeNull();
  });
});

describe('getVisualSettingsSync', () => {
  beforeEach(clearStorage);

  it('returns defaults when both caches are empty', () => {
    expect(getVisualSettingsSync().thumbnailSize).toBe(DEFAULT_VISUAL_SETTINGS.thumbnailSize);
  });

  it('prefers the account’s tab cache and fills missing keys with defaults', async () => {
    await signIn();
    localStorage.setItem('thumbnailSize', 'large');
    sessionStorage.setItem(
      accountStorageKey('visualSettingsCache'),
      JSON.stringify({ thumbnailSize: 'small', updatedAt: Date.now() })
    );
    const settings = getVisualSettingsSync();
    expect(settings.thumbnailSize).toBe('small');
    expect(settings.videoPlayerType).toBe(DEFAULT_VISUAL_SETTINGS.videoPlayerType);
    await signOut();
  });

  it('never shows a tab cache when signed out', () => {
    localStorage.setItem('thumbnailSize', 'large');
    sessionStorage.setItem(
      'visualSettingsCache',
      JSON.stringify({ thumbnailSize: 'small', updatedAt: Date.now() })
    );
    expect(getVisualSettingsSync().thumbnailSize).toBe('large');
  });

  it.each([
    ['absent', null],
    ['invalid JSON', 'not-valid-json'],
  ])('falls back to localStorage when the session cache is %s', (_label, cache) => {
    if (cache) sessionStorage.setItem('visualSettingsCache', cache);
    localStorage.setItem('thumbnailSize', 'large');
    expect(getVisualSettingsSync().thumbnailSize).toBe('large');
  });
});

// -------------------------------------------------------------------
// loadVisualSettings  (async — Core for a signed-in account with user data)
// -------------------------------------------------------------------
describe('loadVisualSettings', () => {
  beforeEach(async () => {
    clearStorage();
    await signOut();
  });

  it('returns this browser’s settings when signed out, without asking Core', async () => {
    localStorage.setItem('thumbnailSize', 'large');
    const settings = await loadVisualSettings();
    expect(settings.thumbnailSize).toBe('large');
    expect(core.getUserSettings).not.toHaveBeenCalled();
  });

  it('returns the settings Core holds for a signed-in account', async () => {
    await signIn();
    await core.putUserSettings('visual', {
      ...DEFAULT_VISUAL_SETTINGS,
      thumbnailSize: 'small',
      updatedAt: Date.now(),
    });

    const settings = await loadVisualSettings();
    expect(settings.thumbnailSize).toBe('small');
    expect(getVisualSettingsSync().thumbnailSize).toBe('small');
  });

  it('starts an account without Core settings from this browser’s signed-out settings', async () => {
    localStorage.setItem('thumbnailSize', 'large');
    await signIn();

    const settings = await loadVisualSettings();
    expect(settings.thumbnailSize).toBe('large');
  });

  it('answers nothing for a Core document it cannot trust (no updatedAt)', async () => {
    await signIn();
    await core.putUserSettings('visual', { thumbnailSize: 'small' });
    localStorage.setItem('thumbnailSize', 'large');

    expect(await loadVisualSettings()).toBeNull();
  });

  it('answers nothing, so the shown settings stay, when Core cannot be reached', async () => {
    await signIn();
    core.getUserSettings.mockRejectedValueOnce(new Error('Network error'));
    localStorage.setItem('thumbnailSize', 'large');

    expect(await loadVisualSettings()).toBeNull();
  });
});

// -------------------------------------------------------------------
// saveVisualSettings  (async)
// -------------------------------------------------------------------
describe('saveVisualSettings', () => {
  beforeEach(async () => {
    clearStorage();
    await signOut();
  });

  it('persists signed-out settings to this browser and not to Core', async () => {
    await saveVisualSettings({ thumbnailSize: 'small' });
    expect(localStorage.getItem('thumbnailSize')).toBe('small');
    expect(core.putUserSettings).not.toHaveBeenCalled();
  });

  it('saves a signed-in account’s settings only through Core, with a per-account tab cache', async () => {
    await signIn();
    await saveVisualSettings({ blurImagesEnabled: true });

    expect(core.coreCollections.state.settings.visual?.value).toMatchObject({
      blurImagesEnabled: true,
    });
    expect(localStorage.getItem('blurImagesEnabled')).toBeNull();
    expect(localStorage.getItem(accountStorageKey('blurImagesEnabled'))).toBeNull();
    const cached = JSON.parse(sessionStorage.getItem(accountStorageKey('visualSettingsCache'))!);
    expect(cached.blurImagesEnabled).toBe(true);
    expect(sessionStorage.getItem('visualSettingsCache')).toBeNull();
  });

  it('keeps an account’s settings in its own browser bucket when Core holds no user data', async () => {
    await signIn();
    core.coreCollections.failWith('user_data_unavailable');

    await saveVisualSettings({ thumbnailSize: 'small' });

    expect(localStorage.getItem(accountStorageKey('thumbnailSize'))).toBe('small');
    expect(localStorage.getItem('thumbnailSize')).toBeNull();
  });

  it('merges partial settings with current settings', async () => {
    localStorage.setItem('thumbnailSize', 'large');
    localStorage.setItem('contentCategory', 'gay');
    await saveVisualSettings({ thumbnailSize: 'small' });
    // contentCategory should still be gay
    expect(localStorage.getItem('contentCategory')).toBe('gay');
    expect(localStorage.getItem('thumbnailSize')).toBe('small');
  });
});

// -------------------------------------------------------------------
// migrateVisualSettingsToCore  (async)
// -------------------------------------------------------------------
describe('migrateVisualSettingsToCore', () => {
  beforeEach(async () => {
    clearStorage();
    await signOut();
  });

  it('returns false when signed out', async () => {
    const result = await migrateVisualSettingsToCore();
    expect(result).toBe(false);
  });

  it('returns false and does not save when Core already has settings', async () => {
    await signIn();
    await core.putUserSettings('visual', { ...DEFAULT_VISUAL_SETTINGS, updatedAt: Date.now() });
    core.putUserSettings.mockClear();

    const result = await migrateVisualSettingsToCore();
    expect(result).toBe(false);
    expect(core.putUserSettings).not.toHaveBeenCalled();
  });

  it('seeds Core with the settings this browser shows and returns true', async () => {
    localStorage.setItem('thumbnailSize', 'small');
    await signIn();

    const result = await migrateVisualSettingsToCore();
    expect(result).toBe(true);
    expect(core.coreCollections.state.settings.visual?.value).toMatchObject({
      thumbnailSize: 'small',
    });
  });

  it('returns false when Core cannot be reached', async () => {
    await signIn();
    core.getUserSettings.mockRejectedValueOnce(new Error('DB error'));

    const result = await migrateVisualSettingsToCore();
    expect(result).toBe(false);
  });
});
