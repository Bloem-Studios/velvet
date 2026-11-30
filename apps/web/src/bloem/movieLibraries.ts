import { useMemo } from 'react';
import { queryOptions, useQuery } from '@tanstack/react-query';

// Bloem: which libraries are movie libraries. The gateway says so (BLOEM_MOVIE_LIBRARY_IDS) at
// GET /api/bloem/config. Any failure, a signed-out 401 included, means no movie libraries, so
// the app keeps its upstream layout; the hook never throws and never holds up rendering.

type BloemConfig = { movieLibraryIds: string[] };

const NO_MOVIE_LIBRARIES: ReadonlySet<string> = new Set();

export const bloemConfigQueryKey = ['bloem', 'config'] as const;

const fetchBloemConfig = async (signal?: AbortSignal): Promise<BloemConfig> => {
  const response = await fetch('/api/bloem/config', { credentials: 'include', signal });
  if (!response.ok) throw new Error(`Bloem config fetch failed: ${response.status}`);
  const body: unknown = await response.json();
  const ids = (body as { movieLibraryIds?: unknown } | null)?.movieLibraryIds;
  if (!Array.isArray(ids)) throw new Error('Bloem config has no movieLibraryIds');
  return { movieLibraryIds: ids.filter((id): id is string => typeof id === 'string') };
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

/** True when `libraryId` is one of `movieLibraryIds` (from useMovieLibraryIds). */
export const isMovieLibrary = (
  movieLibraryIds: ReadonlySet<string>,
  libraryId: string | null | undefined
): boolean => (libraryId ? movieLibraryIds.has(libraryId.toLowerCase()) : false);
