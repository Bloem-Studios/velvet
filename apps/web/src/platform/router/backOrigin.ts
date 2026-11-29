import { useEffect } from 'react';
import { useLocation } from '@tanstack/react-router';

/**
 * The history the back links read. Layout records every entry the app shows, by its
 * TanStack Router index and key, so a page can name the entry before it: the page the person came
 * from. Going back uses real history, so that page comes back as it was (its filters and tab are
 * in its URL; Layout's back-lite restores its scroll).
 *
 * This module is in the app shell, so it holds only the record. Titles, the reads
 * and the labels load with the pages that show a back link (backOriginTitles.ts,
 * backOriginLabel.ts). Only paths are kept in sessionStorage, so a reload in the same tab still
 * knows the kind of the previous page; titles never are.
 */

interface HistoryState {
  __TSR_index?: number;
  __TSR_key?: string;
  key?: string;
}

interface RecordedEntry {
  key: string;
  pathname: string;
}

const STORAGE_KEY = 'velvet.backOrigins.v1';

let entries: Map<number, RecordedEntry> | null = null;

const load = (): Map<number, RecordedEntry> => {
  if (entries) return entries;
  entries = new Map();
  try {
    const parsed: unknown = JSON.parse(window.sessionStorage.getItem(STORAGE_KEY) ?? '[]');
    for (const item of Array.isArray(parsed) ? parsed : []) {
      const [index, key, pathname] = Array.isArray(item) ? item : [];
      if (typeof index === 'number' && typeof key === 'string' && typeof pathname === 'string') {
        entries.set(index, { key, pathname });
      }
    }
  } catch {
    // Storage blocked or damaged: back links fall back to their list pages.
  }
  return entries;
};

export const historyEntryOf = (state: unknown): { index: number; key: string } => {
  const value = (state ?? {}) as HistoryState;
  return { index: value.__TSR_index ?? 0, key: value.__TSR_key ?? value.key ?? '' };
};

/** Records the entry the app is showing now. */
export const recordHistoryEntry = (index: number, key: string, pathname: string): void => {
  const map = load();
  const current = map.get(index);
  if (current?.key === key && current.pathname === pathname) return;
  map.set(index, { key, pathname });
  // A new entry at this index drops the forward entries the browser dropped with it.
  for (const stored of Array.from(map.keys())) if (stored > index) map.delete(stored);
  try {
    const items = Array.from(map, ([at, entry]) => [at, entry.key, entry.pathname]);
    window.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(items.slice(-200)));
  } catch {
    // Best-effort: the in-memory record still serves this page view.
  }
};

/** The entry the app showed at index, if it recorded one. */
export const recordedHistoryEntry = (index: number): RecordedEntry | undefined => load().get(index);

/** Layout's part: records each entry the app shows, so the page after it can name it. */
export const useRecordBackOrigins = (): void => {
  const entry = useLocation({
    select: (location) => {
      const { index, key } = historyEntryOf(location.state);
      return `${index}\u0000${key}\u0000${location.pathname}`;
    },
  });
  useEffect(() => {
    const [index, key, pathname] = entry.split('\u0000');
    if (key) recordHistoryEntry(Number(index), key, pathname);
  }, [entry]);
};

/** Clears the record, for tests. */
export const resetHistoryEntriesForTest = (): void => {
  entries = new Map();
  try {
    window.sessionStorage.removeItem(STORAGE_KEY);
  } catch {
    // Nothing stored.
  }
};
