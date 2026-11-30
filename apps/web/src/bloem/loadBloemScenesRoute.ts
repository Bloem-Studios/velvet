import type { QueryClient } from '@tanstack/react-query';

import { configService } from '../config/runtime';
import { requestedSceneBrowseLibrary } from '../modules/browse/canonicalSceneBrowseQuery';
import { loadScenesRoute } from '../platform/router/routeLoaders';
import { sessionAuthQueryOptions } from '../platform/query/sessionAuthQueryOptions';
import { librariesQueryOptions, resolveLibraryId } from '../platform/velvet/librarySelection';
import { bloemConfigQueryOptions, isMovieLibrary } from './movieLibraries';

// Bloem: the /scenes route loader. In a movie library the page is the Movies grid, which reads
// its own list, so upstream's first Scenes page would be a wasted read; anywhere else, and
// whenever the config or the library list cannot be read, it is upstream's loader unchanged.
// A signed-out visitor reads nothing here, as upstream's loader (its routeViewer) decides.

const signedIn = async (queryClient: QueryClient): Promise<boolean> =>
  configService.getConfigSync().VITE_DISABLE_AUTH === 'true' ||
  (await queryClient.ensureQueryData(sessionAuthQueryOptions())) !== null;

export const loadBloemScenesRoute = async (
  queryClient: QueryClient,
  search: Record<string, unknown>
): Promise<void> => {
  try {
    const config = (await signedIn(queryClient))
      ? await queryClient.ensureQueryData(bloemConfigQueryOptions())
      : null;
    if (config && config.movieLibraryIds.length > 0) {
      const libraries = await queryClient.ensureQueryData(librariesQueryOptions());
      const libraryId = resolveLibraryId(libraries, requestedSceneBrowseLibrary(search));
      if (isMovieLibrary(new Set(config.movieLibraryIds), libraryId)) return;
    }
  } catch {
    // Signed out, or the config failed: no movie libraries, so upstream's page and loader.
  }
  return loadScenesRoute(queryClient, search);
};
