import { useQuery } from '@tanstack/react-query';

import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';

// Bloem: account-wide lists (Continue watching, Favorites) show only the current library's items,
// so each library's content appears under its own switcher entry. Core's Continue and Favorites
// reads take no library, so the lists are filtered after the read; their query keys and caches
// stay account-wide and a switch needs no refetch.

const libraryIdOf = (item: { libraryId?: string | null }): string | null | undefined =>
  item.libraryId;

/**
 * The items in `libraryId`. An item whose library is unknown stays (a browser-stored entry with
 * no scene summary), and with no library resolved yet everything stays.
 */
export function onlyInLibrary<T extends { libraryId?: string | null }>(
  items: readonly T[],
  libraryId: string | null | undefined
): T[];
export function onlyInLibrary<T>(
  items: readonly T[],
  libraryId: string | null | undefined,
  libraryOf: (item: T) => string | null | undefined
): T[];
export function onlyInLibrary<T>(
  items: readonly T[],
  libraryId: string | null | undefined,
  libraryOf: (item: T) => string | null | undefined = libraryIdOf as (item: T) => string
): T[] {
  if (!libraryId) return items as T[];
  const kept = items.filter((item) => {
    const itemLibrary = libraryOf(item);
    return !itemLibrary || itemLibrary === libraryId;
  });
  return kept.length === items.length ? (items as T[]) : kept;
}

/**
 * The library the viewer is looking at (the switcher's choice, else the first library). With
 * `enabled` false (nothing to filter) it reads only the library list already cached.
 */
export const useCurrentLibraryScope = ({ enabled = true }: { enabled?: boolean } = {}): string => {
  const libraries = useQuery({ ...librariesQueryOptions(), enabled });
  return useResolvedLibraryId(libraries.data);
};
