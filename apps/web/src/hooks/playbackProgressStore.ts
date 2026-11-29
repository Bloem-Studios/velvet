import { getPlaybackProgressClearedEventName } from '../utils/playbackUtils';

export interface PlaybackProgress {
  sceneId: string;
  positionSeconds: number;
  durationSeconds: number;
  completed: boolean;
  updatedAt: number;
}

type Listener = () => void;

interface PlaybackProgressEventTarget {
  addEventListener: Window['addEventListener'];
  removeEventListener: Window['removeEventListener'];
}

export interface PlaybackProgressStore {
  subscribe: (listener: Listener) => () => void;
  getSceneProgress: (sceneId: string) => PlaybackProgress | null;
  upsert: (progress: PlaybackProgress) => void;
  remove: (sceneId: string) => void;
  merge: (progressItems: PlaybackProgress[]) => void;
  replaceAll: (progressItems: PlaybackProgress[]) => void;
  clear: () => void;
  getLastFetchTime: () => number;
  setLastFetchTime: (time: number) => void;
  dispose: () => void;
}

export function createPlaybackProgressStore(
  eventTarget?: PlaybackProgressEventTarget
): PlaybackProgressStore {
  const progressCache = new Map<string, PlaybackProgress>();
  const listeners = new Set<Listener>();
  let lastFetchTime = 0;

  const notifyListeners = () => {
    listeners.forEach((listener) => listener());
  };

  const clear = () => {
    progressCache.clear();
    lastFetchTime = 0;
    notifyListeners();
  };

  const handlePlaybackProgressCleared = () => {
    clear();
  };

  if (eventTarget) {
    eventTarget.addEventListener(
      getPlaybackProgressClearedEventName(),
      handlePlaybackProgressCleared
    );
  }

  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSceneProgress(sceneId) {
      return progressCache.get(sceneId) || null;
    },
    upsert(progress) {
      progressCache.set(progress.sceneId, progress);
      notifyListeners();
    },
    remove(sceneId) {
      progressCache.delete(sceneId);
      notifyListeners();
    },
    merge(progressItems) {
      progressItems.forEach((item) => {
        progressCache.set(item.sceneId, item);
      });
      notifyListeners();
    },
    replaceAll(progressItems) {
      progressCache.clear();
      progressItems.forEach((item) => {
        progressCache.set(item.sceneId, item);
      });
      notifyListeners();
    },
    clear,
    getLastFetchTime() {
      return lastFetchTime;
    },
    setLastFetchTime(time) {
      lastFetchTime = time;
    },
    dispose() {
      if (eventTarget) {
        eventTarget.removeEventListener(
          getPlaybackProgressClearedEventName(),
          handlePlaybackProgressCleared
        );
      }
      listeners.clear();
    },
  };
}
