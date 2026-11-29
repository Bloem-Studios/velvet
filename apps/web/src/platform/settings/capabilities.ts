import type { RecommendationMode } from '../../utils/userPreferences';

export type PlayerAdapterKind = 'vidstack' | 'native-fallback';
export type SettingsVideoPlayerType = 'vidstack' | 'native';

export interface SavedNavigationCapabilityInput {
  collectionsEnabled: boolean;
  recommendationMode: RecommendationMode | string;
}

export interface DeviceTokenCapabilityInput {
  isAuthenticated: boolean;
  recommendationMode: RecommendationMode | string;
}

export interface SettingsCapabilitiesInput
  extends SavedNavigationCapabilityInput,
    DeviceTokenCapabilityInput {
  downloadsEnabled: boolean;
  videoPlayerType: SettingsVideoPlayerType | string;
}

export interface SettingsCapabilities {
  canUseCollections: boolean;
  canUseDownloads: boolean;
  canFollowStudios: boolean;
  canShowSavedNavigation: boolean;
  canManageDeviceTokens: boolean;
  playerAdapter: PlayerAdapterKind;
  usesVidstackPlayer: boolean;
  usesNativeFallback: boolean;
}

export const canUsePersonalization = (recommendationMode: RecommendationMode | string): boolean => {
  return recommendationMode !== 'off';
};

export const canShowSavedNavigation = ({
  collectionsEnabled,
}: SavedNavigationCapabilityInput): boolean => {
  return collectionsEnabled;
};

export const canFollowStudios = ({
  collectionsEnabled,
}: SavedNavigationCapabilityInput): boolean => {
  return collectionsEnabled;
};

export const canManageDeviceTokens = ({
  isAuthenticated,
  recommendationMode,
}: DeviceTokenCapabilityInput): boolean => {
  return isAuthenticated && canUsePersonalization(recommendationMode);
};

export const getVideoPlayerAdapterKind = (
  videoPlayerType: SettingsVideoPlayerType | string
): PlayerAdapterKind => {
  return videoPlayerType === 'native' ? 'native-fallback' : 'vidstack';
};

export const getSettingsCapabilities = ({
  collectionsEnabled,
  downloadsEnabled,
  isAuthenticated,
  recommendationMode,
  videoPlayerType,
}: SettingsCapabilitiesInput): SettingsCapabilities => {
  const playerAdapter = getVideoPlayerAdapterKind(videoPlayerType);
  const canShowSavedNavigationValue = canShowSavedNavigation({
    collectionsEnabled,
    recommendationMode,
  });

  return {
    canUseCollections: canShowSavedNavigationValue,
    canUseDownloads: downloadsEnabled,
    canFollowStudios: canFollowStudios({ collectionsEnabled, recommendationMode }),
    canShowSavedNavigation: canShowSavedNavigationValue,
    canManageDeviceTokens: canManageDeviceTokens({ isAuthenticated, recommendationMode }),
    playerAdapter,
    usesVidstackPlayer: playerAdapter === 'vidstack',
    usesNativeFallback: playerAdapter === 'native-fallback',
  };
};
