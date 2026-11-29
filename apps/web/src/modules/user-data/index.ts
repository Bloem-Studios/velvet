export {
  LOCAL_USER_DATA_COLLECTION_KEYS,
  localUserDataCollections,
  type LocalUserDataCollectionName,
  playbackProgressCollection,
  userPreferencesCollection,
  viewingHistoryCollection,
} from './localUserDataCollections';
export type {
  LocalPlaybackProgressRecord,
  LocalUserPreferenceRecord,
  LocalViewingHistoryRecord,
  ViewingHistoryEntityRef,
} from './localUserDataCollections';
export {
  clearViewingHistory,
  exportViewingHistory,
  getViewingHistoryPlayCount,
  hydrateViewingHistory,
  moveBrowserHistoryToCore,
  readViewingHistory,
  recordSceneView,
  recordSceneWatchProgress,
  VIEWING_HISTORY_LIMIT,
  VIEWING_HISTORY_UPDATED_EVENT,
  type ViewedSceneDetails,
  type ViewedSceneInput,
  type ViewingHistory,
} from './viewingHistory';
export { getSessionMode, SESSION_MODES, setSessionMode, type SessionMode } from './sessionMode';
export { accountStorageKey, lastAccountDigest, resolveAccountDigest } from './accountBuckets';
export {
  inUserDataHome,
  lastUserDataHome,
  resolveUserDataHome,
  type UserDataHome,
} from './userDataHome';

export { bootstrapUserDataModule, USER_DATA_EXTENSION_ID } from './module';
export type { UserDataModuleState } from './module';
