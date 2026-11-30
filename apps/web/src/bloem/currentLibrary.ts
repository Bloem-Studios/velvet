import { useSyncExternalStore } from 'react';
import type { QueryClient, QueryKey } from '@tanstack/react-query';

import { queryKeys } from '../platform/query/keys';

// Bloem: the library this browser is looking at. A module-level store, not only React state,
// because catalog reads outside React (search, settings, the older browse pages) take their
// library from getDefaultLibraryId. librarySelection.resolveLibraryId falls back to it.

export const CURRENT_LIBRARY_STORAGE_KEY = 'bloem.currentLibraryId';

// localStorage can be missing or throw (private mode, blocked storage): the choice then lasts
// for this page only.
const readStored = (): string | null => {
  try {
    return globalThis.localStorage?.getItem(CURRENT_LIBRARY_STORAGE_KEY) || null;
  } catch {
    return null;
  }
};

const writeStored = (id: string): void => {
  try {
    globalThis.localStorage?.setItem(CURRENT_LIBRARY_STORAGE_KEY, id);
  } catch {
    // Not saved; the in-memory choice still holds.
  }
};

let currentLibraryId: string | null = readStored();
const listeners = new Set<() => void>();

const notify = () => {
  for (const listener of [...listeners]) listener();
};

/** The saved choice. It may name a deleted library; resolveLibraryId checks it. */
export const getCurrentLibraryId = (): string | null => currentLibraryId;

export const setCurrentLibraryId = (id: string): void => {
  if (!id || id === currentLibraryId) return;
  currentLibraryId = id;
  writeStored(id);
  notify();
};

export const subscribeCurrentLibrary = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

/** Reads the saved choice again (another tab, or a test resetting storage). */
export const reloadCurrentLibraryFromStorage = (): void => {
  const stored = readStored();
  if (stored === currentLibraryId) return;
  currentLibraryId = stored;
  notify();
};

export const useCurrentLibraryId = (): string | null =>
  useSyncExternalStore(subscribeCurrentLibrary, getCurrentLibraryId, getCurrentLibraryId);

/**
 * Reads whose key does not name a library but whose fetch asks getDefaultLibraryId: the older
 * browse lists (scenes, performers, studios, tags). Reads that name their library in the key
 * follow a switch by their key changing.
 */
const DEFAULT_LIBRARY_QUERY_ROOTS: readonly QueryKey[] = [
  queryKeys.scenesRoot(),
  queryKeys.performersRoot(),
  queryKeys.studiosRoot(),
  [queryKeys.tags({})[0]],
];

/** Makes `id` the current library and refreshes the reads that follow it implicitly. */
export const switchCurrentLibrary = (client: QueryClient, id: string): void => {
  if (!id || id === currentLibraryId) return;
  setCurrentLibraryId(id);
  for (const queryKey of DEFAULT_LIBRARY_QUERY_ROOTS) void client.invalidateQueries({ queryKey });
};
