import { useSyncExternalStore } from 'react';
import type { QueryClient, QueryKey } from '@tanstack/react-query';

import { configService } from '../config/runtime';
import { resolveBrowserDeviceClass } from '../platform/policy/clientPolicy';
import { accountSubject } from '../platform/query/accountSubject';
import { effectiveClientPolicyQueryOptions } from '../platform/query/clientPolicyQueryOptions';
import { queryKeys } from '../platform/query/keys';
import type { SessionUser } from '../platform/query/sessionAuthQueryOptions';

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

// Admin uses `library` for the library being administered (its picker and review links), not
// the one being browsed, so on /admin and below the address never names the browsing library.
const isAdminPath = (pathname: string): boolean =>
  pathname === '/admin' || pathname.startsWith('/admin/');

/** The browsing library the address names, or '' when it names none. */
export const urlLibrary = (pathname: string, search: Record<string, unknown>): string =>
  !isAdminPath(pathname) && typeof search.library === 'string' ? search.library : '';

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

// The longest a switch waits for the new library's client policy before switching anyway.
const POLICY_PREFETCH_LIMIT_MS = 2_000;

/**
 * Loads the library's effective client policy under the key ClientPolicyProvider reads it by.
 * Without it, the provider would briefly have no policy for the new library: images would blank
 * and the image caches would be purged as if images were not allowed. Resolves at once when the
 * policy is cached or there is no session; never rejects; waits at most POLICY_PREFETCH_LIMIT_MS.
 */
const prefetchLibraryPolicy = async (client: QueryClient, id: string): Promise<void> => {
  const authDisabled = configService.getConfigSync().VITE_DISABLE_AUTH === 'true';
  const user = client.getQueryData<SessionUser | null>(queryKeys.session());
  if (!authDisabled && !user) return;
  const options = effectiveClientPolicyQueryOptions(
    id,
    resolveBrowserDeviceClass(),
    accountSubject(user) ?? ''
  );
  if (client.getQueryData(options.queryKey) !== undefined) return;
  let timer: ReturnType<typeof setTimeout> | undefined;
  await Promise.race([
    client.prefetchQuery(options),
    new Promise<void>((resolve) => {
      timer = setTimeout(resolve, POLICY_PREFETCH_LIMIT_MS);
    }),
  ]);
  clearTimeout(timer);
};

let switchGeneration = 0;

/**
 * Makes `id` the current library, once its client policy is loaded, and refreshes the reads that
 * follow it implicitly. A later switch supersedes one still waiting for its policy.
 */
export const switchCurrentLibrary = async (client: QueryClient, id: string): Promise<void> => {
  if (!id) return;
  const generation = ++switchGeneration;
  if (id === currentLibraryId) return;
  await prefetchLibraryPolicy(client, id);
  if (generation !== switchGeneration) return;
  setCurrentLibraryId(id);
  for (const queryKey of DEFAULT_LIBRARY_QUERY_ROOTS) void client.invalidateQueries({ queryKey });
};
