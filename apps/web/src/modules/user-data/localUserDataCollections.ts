import { createLocalCollection } from './localCollections';

export const LOCAL_USER_DATA_COLLECTION_KEYS = {
  viewingHistory: 'stash.userData.viewingHistory.v1',
  playbackProgress: 'stash.userData.playbackProgress.v1',
  userPreferences: 'stash.userData.preferences.v1',
} as const;

export interface ViewingHistoryEntityRef {
  id: string;
  name: string;
}

export interface LocalViewingHistoryRecord {
  id: string;
  sceneId: string;
  /** Epoch seconds of the most recent view. */
  viewedAt: number;
  title?: string;
  watchDuration?: number;
  activeWatchSeconds?: number;
  duration?: number;
  thumbnailUrl?: string;
  studio?: ViewingHistoryEntityRef;
  performers?: ViewingHistoryEntityRef[];
  tags?: ViewingHistoryEntityRef[];
  playCount?: number;
}

export interface LocalPlaybackProgressRecord {
  sceneId: string;
  positionSeconds: number;
  durationSeconds?: number;
  completed?: boolean;
  updatedAt: number;
}

export interface LocalUserPreferenceRecord {
  id: string;
  value: unknown;
  updatedAt: number;
}

// The signed-out buckets. Signed-in accounts get their own (see accountBuckets).
export const viewingHistoryCollection = createLocalCollection<LocalViewingHistoryRecord>({
  id: 'user-owned-viewing-history',
  storageKey: LOCAL_USER_DATA_COLLECTION_KEYS.viewingHistory,
  getKey: (item) => item.id,
});

export const playbackProgressCollection = createLocalCollection<LocalPlaybackProgressRecord>({
  id: 'user-owned-playback-progress',
  storageKey: LOCAL_USER_DATA_COLLECTION_KEYS.playbackProgress,
  getKey: (item) => item.sceneId,
});

export const userPreferencesCollection = createLocalCollection<LocalUserPreferenceRecord>({
  id: 'user-owned-preferences',
  storageKey: LOCAL_USER_DATA_COLLECTION_KEYS.userPreferences,
  getKey: (item) => item.id,
});

export const localUserDataCollections = {
  viewingHistory: viewingHistoryCollection,
  playbackProgress: playbackProgressCollection,
  userPreferences: userPreferencesCollection,
} as const;

export type LocalUserDataCollectionName = keyof typeof localUserDataCollections;
