import { queryOptions, useQuery, type QueryClient } from '@tanstack/react-query';

import { getCurrentLibraryId, useCurrentLibraryId } from '../../bloem/currentLibrary';
import { queryClient } from '../query/client';
import { queryKeys } from '../query/keys';
import { listVelvetLibraries, type VelvetLibrary } from './canonicalScenesSdk';

// Library selection: the one place the web reads the library list and decides
// which library a view shows. Every caller shares one cached list, so a library
// created or deleted in admin reaches every view through refreshLibraries.

export const librariesQueryOptions = () =>
  queryOptions({
    queryKey: queryKeys.libraries(),
    queryFn: ({ signal }) => listVelvetLibraries(signal),
    staleTime: 5 * 60_000,
  });

/**
 * The first non-empty explicit choice (picker, then URL), otherwise the current library
 * (bloem/currentLibrary) while it still exists, otherwise the first library.
 */
export const resolveLibraryId = (
  libraries: readonly Pick<VelvetLibrary, 'id'>[] | undefined,
  ...preferred: Array<string | undefined>
): string => {
  const explicit = preferred.find((id) => Boolean(id));
  if (explicit) return explicit;
  const current = getCurrentLibraryId();
  if (current && libraries?.some(({ id }) => id === current)) return current;
  return libraries?.[0]?.id || '';
};

/** resolveLibraryId for a component: it renders again when the current library changes. */
export const useResolvedLibraryId = (
  libraries: readonly Pick<VelvetLibrary, 'id'>[] | undefined,
  ...preferred: Array<string | undefined>
): string => {
  useCurrentLibraryId();
  return resolveLibraryId(libraries, ...preferred);
};

export interface LibrarySelection {
  libraries: VelvetLibrary[];
  /** Empty until a library is known. */
  libraryId: string;
  isLoading: boolean;
  isError: boolean;
  error: Error | null;
}

const NO_LIBRARIES: VelvetLibrary[] = [];

export function useLibrarySelection(...preferred: Array<string | undefined>): LibrarySelection {
  const query = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(query.data, ...preferred);
  return {
    libraries: query.data ?? NO_LIBRARIES,
    libraryId,
    isLoading: query.isLoading,
    isError: query.isError,
    error: query.error,
  };
}

/**
 * The default library for callers outside React (search, settings, catalog reads): the current
 * library while it exists, otherwise the first.
 */
export const getDefaultLibraryId = async (signal?: AbortSignal): Promise<string> => {
  const libraries = await queryClient.fetchQuery({
    ...librariesQueryOptions(),
    queryFn: () => listVelvetLibraries(signal),
  });
  const libraryId = resolveLibraryId(libraries);
  if (!libraryId) throw new Error('No Velvet library is available.');
  return libraryId;
};

/** Call after creating, renaming, or deleting a library. */
export const refreshLibraries = (client: QueryClient): Promise<void> =>
  client.invalidateQueries({ queryKey: queryKeys.libraries() });
