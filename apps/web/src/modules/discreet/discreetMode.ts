import { useSyncExternalStore } from 'react';

/**
 * Discreet mode is a per-device choice, kept in this browser's localStorage like the
 * other device settings (the interactive device plugin, the app language). It never goes to
 * Velvet Core or the user-data plugin, and it is off unless this device turned it on.
 */
export const DISCREET_MODE_STORAGE_KEY = 'velvet.discreetMode';

/** The neutral name shown while discreet mode covers the app. */
export const DISCREET_TITLE = 'Velvet';

const CHANGE_EVENT = 'velvet-discreet-mode-change';

export function readDiscreetMode(): boolean {
  try {
    return window.localStorage.getItem(DISCREET_MODE_STORAGE_KEY) === 'on';
  } catch {
    return false;
  }
}

export function setDiscreetMode(enabled: boolean): void {
  try {
    if (enabled) window.localStorage.setItem(DISCREET_MODE_STORAGE_KEY, 'on');
    else window.localStorage.removeItem(DISCREET_MODE_STORAGE_KEY);
  } catch (error) {
    console.warn('Discreet mode could not be saved on this device.', error);
  }
  window.dispatchEvent(new Event(CHANGE_EVENT));
}

function subscribe(onChange: () => void): () => void {
  // Another tab changing the setting changes it here too.
  const onStorage = (event: StorageEvent) => {
    if (event.key === null || event.key === DISCREET_MODE_STORAGE_KEY) onChange();
  };
  window.addEventListener(CHANGE_EVENT, onChange);
  window.addEventListener('storage', onStorage);
  return () => {
    window.removeEventListener(CHANGE_EVENT, onChange);
    window.removeEventListener('storage', onStorage);
  };
}

export const useDiscreetMode = (): boolean =>
  useSyncExternalStore(subscribe, readDiscreetMode, () => false);
