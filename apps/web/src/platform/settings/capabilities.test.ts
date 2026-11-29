import { describe, expect, it } from 'vitest';

import {
  canFollowStudios,
  canManageDeviceTokens,
  canShowSavedNavigation,
  getSettingsCapabilities,
  getVideoPlayerAdapterKind,
} from './capabilities';

describe('settings capabilities', () => {
  it('shows saved navigation whenever user-data collections are available', () => {
    expect(
      canShowSavedNavigation({
        collectionsEnabled: true,
        recommendationMode: 'local',
      })
    ).toBe(true);
    expect(
      canShowSavedNavigation({
        collectionsEnabled: true,
        recommendationMode: 'off',
      })
    ).toBe(true);
    expect(
      canShowSavedNavigation({
        collectionsEnabled: false,
        recommendationMode: 'local',
      })
    ).toBe(false);
  });

  it('limits device token management to authenticated personalized sessions', () => {
    expect(canManageDeviceTokens({ isAuthenticated: true, recommendationMode: 'account' })).toBe(
      true
    );
    expect(canManageDeviceTokens({ isAuthenticated: true, recommendationMode: 'off' })).toBe(false);
    expect(canManageDeviceTokens({ isAuthenticated: false, recommendationMode: 'local' })).toBe(
      false
    );
  });

  it('enables studio following when user-data collections are available', () => {
    expect(canFollowStudios({ collectionsEnabled: true, recommendationMode: 'local' })).toBe(true);
    expect(canFollowStudios({ collectionsEnabled: true, recommendationMode: 'account' })).toBe(
      true
    );
    expect(canFollowStudios({ collectionsEnabled: true, recommendationMode: 'off' })).toBe(true);
    expect(canFollowStudios({ collectionsEnabled: false, recommendationMode: 'local' })).toBe(
      false
    );
  });

  it('names Vidstack as the primary player and native as the fallback adapter', () => {
    expect(getVideoPlayerAdapterKind('vidstack')).toBe('vidstack');
    expect(getVideoPlayerAdapterKind('native')).toBe('native-fallback');
  });

  it('groups settings capability decisions for UI surfaces', () => {
    expect(
      getSettingsCapabilities({
        collectionsEnabled: true,
        downloadsEnabled: false,
        isAuthenticated: true,
        recommendationMode: 'local',
        videoPlayerType: 'native',
      })
    ).toEqual({
      canUseCollections: true,
      canUseDownloads: false,
      canFollowStudios: true,
      canShowSavedNavigation: true,
      canManageDeviceTokens: true,
      playerAdapter: 'native-fallback',
      usesVidstackPlayer: false,
      usesNativeFallback: true,
    });
  });
});
