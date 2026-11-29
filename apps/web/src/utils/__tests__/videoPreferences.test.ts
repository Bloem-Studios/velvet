// @vitest-environment node
import { describe, it, expect, vi, beforeEach } from 'vitest';

import {
  getVideoPreferences,
  saveVideoPreferences,
  recordUserUnmuted,
  hasUserUnmuted,
  resetVideoPreferences,
  getPreferredVideoVolume,
  savePreferredVideoVolume,
} from '../videoPreferences';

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

const STORAGE_KEY = 'stash_video_preferences';

let localStorageMock: ReturnType<typeof createStorageMock>;

beforeEach(() => {
  localStorageMock = createStorageMock();
  vi.stubGlobal('localStorage', localStorageMock);
});

const storePrefs = (value: unknown) =>
  localStorageMock.getItem.mockReturnValue(
    typeof value === 'string' ? value : JSON.stringify(value)
  );
const lastWrite = () => JSON.parse(localStorageMock.setItem.mock.calls[0][1]);

describe('getVideoPreferences', () => {
  it('reads stored preferences from its key', () => {
    storePrefs({ userHasUnmuted: true, timestamp: 1234567890, volume: 0.42 });
    expect(getVideoPreferences()).toMatchObject({
      userHasUnmuted: true,
      timestamp: 1234567890,
      volume: 0.42,
    });
    expect(localStorageMock.getItem).toHaveBeenCalledWith(STORAGE_KEY);
  });

  it.each([
    ['nothing is stored', null],
    ['the stored JSON is corrupt', 'NOT_VALID_JSON{{{'],
    ['userHasUnmuted is missing', { timestamp: 9999 }],
  ])('defaults userHasUnmuted to false when %s', (_label, stored) => {
    if (stored) storePrefs(stored);
    const prefs = getVideoPreferences();
    expect(prefs.userHasUnmuted).toBe(false);
    expect(typeof prefs.timestamp).toBe('number');
  });

  it('defaults timestamp to a number when it is missing', () => {
    storePrefs({ userHasUnmuted: true });
    expect(typeof getVideoPreferences().timestamp).toBe('number');
  });
});

describe('video volume preference', () => {
  it.each([
    ['nothing is stored', null, 1],
    ['a volume is stored', { userHasUnmuted: true, volume: 0.35, timestamp: 1 }, 0.35],
    ['the stored volume is invalid', { userHasUnmuted: true, volume: 5, timestamp: 1 }, 1],
  ])('reads %s', (_label, stored, expected) => {
    if (stored) storePrefs(stored);
    expect(getPreferredVideoVolume()).toBe(expected);
  });

  it('persists the user-selected volume', () => {
    savePreferredVideoVolume(0.6);
    expect(lastWrite().volume).toBe(0.6);
  });
});

describe('saveVideoPreferences', () => {
  it('writes to its key with a fresh timestamp', () => {
    const before = Date.now();
    saveVideoPreferences({ userHasUnmuted: true });
    expect(localStorageMock.setItem).toHaveBeenCalledWith(
      STORAGE_KEY,
      expect.stringContaining('"userHasUnmuted":true')
    );
    expect(lastWrite().timestamp).toBeGreaterThanOrEqual(before);
  });

  it('merges with existing preferences rather than replacing them', () => {
    storePrefs({ userHasUnmuted: true, timestamp: 111 });
    saveVideoPreferences({ timestamp: 999 });
    expect(lastWrite().userHasUnmuted).toBe(true);
  });

  it('handles localStorage errors gracefully', () => {
    localStorageMock.setItem.mockImplementation(() => {
      throw new Error('QuotaExceededError');
    });
    expect(() => saveVideoPreferences({ userHasUnmuted: true })).not.toThrow();
  });
});

describe('unmute preference', () => {
  it.each([
    ['nothing stored', null],
    ['already unmuted', { userHasUnmuted: true, timestamp: 111 }],
  ])('recordUserUnmuted stores true (%s)', (_label, stored) => {
    if (stored) storePrefs(stored);
    recordUserUnmuted();
    expect(lastWrite().userHasUnmuted).toBe(true);
  });

  it.each([
    [null, false],
    [{ userHasUnmuted: true, timestamp: 1 }, true],
    [{ userHasUnmuted: false, timestamp: 1 }, false],
  ])('hasUserUnmuted reads %j as %s', (stored, expected) => {
    if (stored) storePrefs(stored);
    expect(hasUserUnmuted()).toBe(expected);
  });
});

describe('resetVideoPreferences', () => {
  it('removes the key so defaults return', () => {
    resetVideoPreferences();
    expect(localStorageMock.removeItem).toHaveBeenCalledWith(STORAGE_KEY);
    expect(getVideoPreferences().userHasUnmuted).toBe(false);
  });

  it('handles localStorage errors gracefully', () => {
    localStorageMock.removeItem.mockImplementation(() => {
      throw new Error('SecurityError');
    });
    expect(() => resetVideoPreferences()).not.toThrow();
  });
});
