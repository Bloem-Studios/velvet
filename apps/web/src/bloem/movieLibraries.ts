import { useMemo } from 'react';
import { queryOptions, useQuery, type QueryClient } from '@tanstack/react-query';

// Bloem: which libraries are movie libraries and which are VR libraries. The gateway says so
// (BLOEM_MOVIE_LIBRARY_IDS, BLOEM_VR_LIBRARY_IDS) at GET /api/bloem/config. Any failure, a
// signed-out 401 included, means none of either, so the app keeps its upstream layout; the hooks
// never throw and never hold up rendering. A gateway from before the VR setting sends no
// vrLibraryIds: no VR libraries.

type BloemConfig = { movieLibraryIds: string[]; vrLibraryIds: string[] };

const NO_MOVIE_LIBRARIES: ReadonlySet<string> = new Set();
const NO_VR_LIBRARIES: ReadonlySet<string> = new Set();

const stringIds = (ids: unknown[]): string[] =>
  ids.filter((id): id is string => typeof id === 'string');

export const bloemConfigQueryKey = ['bloem', 'config'] as const;

const fetchBloemConfig = async (signal?: AbortSignal): Promise<BloemConfig> => {
  const response = await fetch('/api/bloem/config', { credentials: 'include', signal });
  if (!response.ok) throw new Error(`Bloem config fetch failed: ${response.status}`);
  const body = (await response.json()) as {
    movieLibraryIds?: unknown;
    vrLibraryIds?: unknown;
  } | null;
  const ids = body?.movieLibraryIds;
  if (!Array.isArray(ids)) throw new Error('Bloem config has no movieLibraryIds');
  const vrIds = body?.vrLibraryIds;
  return {
    movieLibraryIds: stringIds(ids),
    vrLibraryIds: Array.isArray(vrIds) ? stringIds(vrIds) : [],
  };
};

/** The gateway config read; the route loader (loadBloemScenesRoute) shares it with the hook. */
export const bloemConfigQueryOptions = () =>
  queryOptions({
    queryKey: bloemConfigQueryKey,
    queryFn: ({ signal }) => fetchBloemConfig(signal),
    staleTime: 5 * 60_000,
    retry: false,
  });

/** The movie library ids, and whether the answer is still on its way (false once it failed). */
export const useMovieLibraryConfig = (): { ids: ReadonlySet<string>; isPending: boolean } => {
  const { data, isPending } = useQuery(bloemConfigQueryOptions());
  // Rebuilt only when the response changes, so consumers can depend on the set.
  const ids = useMemo(
    () =>
      data && data.movieLibraryIds.length > 0 ? new Set(data.movieLibraryIds) : NO_MOVIE_LIBRARIES,
    [data]
  );
  return { ids, isPending };
};

export const useMovieLibraryIds = (): ReadonlySet<string> => useMovieLibraryConfig().ids;

/**
 * The VR library ids. `enabled: false` reads nothing (an empty set); `queryClient` serves callers
 * that may render outside a QueryClientProvider.
 */
export const useVrLibraryIds = ({
  enabled = true,
  queryClient,
}: { enabled?: boolean; queryClient?: QueryClient } = {}): ReadonlySet<string> => {
  const { data } = useQuery({ ...bloemConfigQueryOptions(), enabled }, queryClient);
  return useMemo(
    () => (data && data.vrLibraryIds.length > 0 ? new Set(data.vrLibraryIds) : NO_VR_LIBRARIES),
    [data]
  );
};

const inLibrarySet = (ids: ReadonlySet<string>, libraryId: string | null | undefined): boolean =>
  libraryId ? ids.has(libraryId.toLowerCase()) : false;

/** True when `libraryId` is one of `movieLibraryIds` (from useMovieLibraryIds). */
export const isMovieLibrary = (
  movieLibraryIds: ReadonlySet<string>,
  libraryId: string | null | undefined
): boolean => inLibrarySet(movieLibraryIds, libraryId);

/** True when `libraryId` is one of `vrLibraryIds` (from useVrLibraryIds). */
export const isVrLibrary = (
  vrLibraryIds: ReadonlySet<string>,
  libraryId: string | null | undefined
): boolean => inLibrarySet(vrLibraryIds, libraryId);
