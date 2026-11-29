import { describe, expect, it, beforeEach } from 'vitest';
import {
  consumeBrowseBackLitePosition,
  isBrowseBackLitePath,
  saveBrowseBackLitePosition,
} from '../browseBackLite';

const storageState: Record<string, string> = {};
const storageMock = {
  getItem: (key: string) => (key in storageState ? storageState[key] : null),
  setItem: (key: string, value: string) => {
    storageState[key] = value;
  },
  removeItem: (key: string) => {
    delete storageState[key];
  },
  clear: () => {
    Object.keys(storageState).forEach((key) => delete storageState[key]);
  },
};

describe('browseBackLite', () => {
  beforeEach(() => {
    Object.defineProperty(window, 'localStorage', {
      value: storageMock,
      configurable: true,
      writable: true,
    });

    storageMock.clear();
  });

  it('matches only the supported browse routes', () => {
    expect(isBrowseBackLitePath('/')).toBe(true);
    expect(isBrowseBackLitePath('/scenes')).toBe(true);
    expect(isBrowseBackLitePath('/search')).toBe(true);
    expect(isBrowseBackLitePath('/collection')).toBe(true);
    expect(isBrowseBackLitePath('/favorites')).toBe(true);
    expect(isBrowseBackLitePath('/performers')).toBe(true);
    expect(isBrowseBackLitePath('/performer/16629')).toBe(true);
    expect(isBrowseBackLitePath('/studios')).toBe(true);
    expect(isBrowseBackLitePath('/studio/403')).toBe(true);
    expect(isBrowseBackLitePath('/tags')).toBe(true);
    expect(isBrowseBackLitePath('/galleries')).toBe(true);
    expect(isBrowseBackLitePath('/playlists')).toBe(true);
    expect(isBrowseBackLitePath('/playlist/12')).toBe(true);
    expect(isBrowseBackLitePath('/scene/scene-1')).toBe(false);
  });

  it('saves and consumes a browse position from localStorage as a one-shot entry', () => {
    saveBrowseBackLitePosition({ pathname: '/scenes', search: '?q=test' }, 420, 1000);

    expect(consumeBrowseBackLitePosition({ pathname: '/scenes', search: '?q=test' }, 1001)).toBe(
      420
    );
    expect(
      consumeBrowseBackLitePosition({ pathname: '/scenes', search: '?q=test' }, 1002)
    ).toBeNull();
  });

  it('ignores and clears stale entries', () => {
    saveBrowseBackLitePosition({ pathname: '/search', search: '' }, 250, 1000);

    expect(
      consumeBrowseBackLitePosition({ pathname: '/search', search: '' }, 1000 + 1000 * 60 * 60)
    ).toBeNull();
  });
});
