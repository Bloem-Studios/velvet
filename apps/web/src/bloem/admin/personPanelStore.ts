import { useSyncExternalStore } from 'react';

/**
 * Which person's panel is open (Bloem), by account digest; null when none is. A module store so
 * any admin page can open the panel without a provider in upstream's tree.
 */
let openDigest: string | null = null;
const listeners = new Set<() => void>();

const notify = () => {
  for (const listener of listeners) listener();
};

export const openPersonPanel = (accountDigest: string): void => {
  if (openDigest === accountDigest) return;
  openDigest = accountDigest;
  notify();
};

export const closePersonPanel = (): void => {
  if (openDigest === null) return;
  openDigest = null;
  notify();
};

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

const snapshot = () => openDigest;

/** The account digest whose panel is open, or null. */
export const usePersonPanel = (): string | null =>
  useSyncExternalStore(subscribe, snapshot, snapshot);
