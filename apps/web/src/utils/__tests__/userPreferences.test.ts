import { describe, it, expect, vi, beforeEach } from 'vitest';

// These tests are about preferences on a deployment without a personalization PIN, where the
// device-local lock (tested in personalizationLock.test.ts) shows the stored mode.
vi.mock('../personalizationLock', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../personalizationLock')>()),
  shownMode: (_digest: string | null, stored: string) => stored,
}));

// ─── Module mocks (must be declared before imports) ───────────────────────────

vi.mock('../../config/runtime', () => ({
  configService: {
    getConfigSync: vi.fn(() => ({
      VITE_ENABLE_DOWNLOADS: false,
    })),
  },
}));

import { configService } from '../../config/runtime';
import { resetUserDataHome } from '../../modules/user-data/userDataHome';
import { observeOfflineAccount } from '../../modules/user-data/accountSync';
import {
  getUserPreferences,
  setUserPreferences,
  resetUserPreferences,
  isDownloadsEnabled,
  DEFAULT_USER_PREFERENCES,
} from '../userPreferences';

// ─── Storage mock ────────────────────────────────────────────────────────────

const createStorageMock = () => {
  const store: Record<string, string> = {};
  return {
    getItem: vi.fn((key: string) => store[key] ?? null),
    setItem: vi.fn((key: string, value: string) => {
      store[key] = value;
    }),
    removeItem: vi.fn((key: string) => {
      delete store[key];
    }),
    clear: vi.fn(() => {
      Object.keys(store).forEach((k) => delete store[k]);
    }),
    get length() {
      return Object.keys(store).length;
    },
    key: vi.fn((i: number) => Object.keys(store)[i] ?? null),
  };
};

const STORAGE_KEY = 'userPreferences';

let localStorageMock: ReturnType<typeof createStorageMock>;

beforeEach(() => {
  // As SessionAuthProvider does once the session answers: this tab is signed out.
  observeOfflineAccount(null);
  resetUserDataHome();
  localStorageMock = createStorageMock();
  vi.stubGlobal('localStorage', localStorageMock);
  vi.stubGlobal('fetch', vi.fn());
  vi.stubGlobal('window', { dispatchEvent: vi.fn() });
});

const storePrefs = (value: unknown) =>
  localStorageMock.getItem.mockReturnValue(
    typeof value === 'string' ? value : JSON.stringify(value)
  );
const lastWrite = () => JSON.parse(localStorageMock.setItem.mock.calls[0][1]);
const DEFAULTS = { recommendationMode: 'off', analyticsOptIn: false, dataRetention: 'session' };

describe('DEFAULT_USER_PREFERENCES', () => {
  it('opts out of recommendations and analytics, keeps session data, and is timestamped', () => {
    expect(DEFAULT_USER_PREFERENCES).toMatchObject(DEFAULTS);
    expect(typeof DEFAULT_USER_PREFERENCES.createdAt).toBe('number');
    expect(typeof DEFAULT_USER_PREFERENCES.updatedAt).toBe('number');
  });
});

describe('getUserPreferences', () => {
  it.each([
    ['nothing is stored', null, DEFAULTS],
    ['the stored JSON is corrupt', 'INVALID{{JSON', DEFAULTS],
    ['part is stored', { analyticsOptIn: true }, { ...DEFAULTS, analyticsOptIn: true }],
    [
      'local mode is stored',
      { recommendationMode: 'local', analyticsOptIn: true },
      { ...DEFAULTS, recommendationMode: 'local', analyticsOptIn: true },
    ],
    [
      'account mode is stored',
      { recommendationMode: 'account' },
      { ...DEFAULTS, recommendationMode: 'account' },
    ],
  ])('merges with defaults when %s', (_label, stored, expected) => {
    if (stored) storePrefs(stored);
    expect(getUserPreferences()).toMatchObject(expected);
    expect(localStorageMock.getItem).toHaveBeenCalledWith(STORAGE_KEY);
  });
});

describe('setUserPreferences', () => {
  it('writes merged preferences to its key with a fresh updatedAt and returns them', () => {
    storePrefs({ recommendationMode: 'local', analyticsOptIn: true });
    const before = Date.now();

    const result = setUserPreferences({ analyticsOptIn: false });

    expect(localStorageMock.setItem).toHaveBeenCalledWith(
      STORAGE_KEY,
      expect.stringContaining('"recommendationMode":"local"')
    );
    expect(lastWrite()).toMatchObject({ recommendationMode: 'local', analyticsOptIn: false });
    expect(lastWrite().updatedAt).toBeGreaterThanOrEqual(before);
    expect(result).toMatchObject({ recommendationMode: 'local', analyticsOptIn: false });
  });

  it('does not make a server request for signed-out preferences', async () => {
    setUserPreferences({ analyticsOptIn: true });
    await Promise.resolve();
    expect(fetch).not.toHaveBeenCalled();
  });
});

describe('resetUserPreferences', () => {
  it('removes the key and returns defaults, which reads then see', () => {
    const result = resetUserPreferences();
    expect(localStorageMock.removeItem).toHaveBeenCalledWith(STORAGE_KEY);
    expect(result).toMatchObject(DEFAULTS);
    expect(getUserPreferences().recommendationMode).toBe('off');
  });
});

describe('isDownloadsEnabled', () => {
  it.each([
    [undefined, false],
    [true, true],
    [false, false],
  ])('reports config %s as %s', (enabled, expected) => {
    if (enabled !== undefined) {
      vi.mocked(configService.getConfigSync).mockReturnValueOnce({
        VITE_ENABLE_DOWNLOADS: enabled,
      } as any);
    }
    expect(isDownloadsEnabled()).toBe(expected);
  });
});
