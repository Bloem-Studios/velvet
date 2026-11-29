import type { AccountBucket } from '../modules/user-data/accountBuckets';

const PLAYBACK_PROGRESS_CLEARED_EVENT = 'playback-progress-cleared';

const debugLog = (...args: unknown[]) => {
  if (import.meta.env.DEV) {
    console.log(...args);
  }
};

export function dispatchPlaybackProgressClearedEvent(): void {
  window.dispatchEvent(new Event(PLAYBACK_PROGRESS_CLEARED_EVENT));
}

export function getPlaybackProgressClearedEventName(): string {
  return PLAYBACK_PROGRESS_CLEARED_EVENT;
}

/**
 * Clears the playback progress this browser keeps for one account (signed-out use is an account
 * of its own, and so is a sign-in whose Core holds no user data): that account's own bucket only,
 * while it is still the current account (AccountChangedError otherwise). Progress Core holds is
 * erased with the rest of the account's Core user data (eraseUserData), so no request is sent here.
 */
export async function clearAllPlaybackProgress(bucket: AccountBucket): Promise<void> {
  try {
    // Loaded on use, so readers of the event name do not load the browser collections.
    const { clearBrowserPlaybackProgressOf } =
      await import('../modules/user-data/localPlaybackProgress');
    await clearBrowserPlaybackProgressOf(bucket);
    dispatchPlaybackProgressClearedEvent();
    debugLog('Cleared all playback progress');
  } catch (error) {
    console.error('Failed to clear playback progress:', error);
    throw error;
  }
}
