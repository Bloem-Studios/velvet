import React from 'react';
import { useSearch } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import CanonicalScenes from '../app/pages/CanonicalScenes';
import { requestedSceneBrowseLibrary } from '../modules/browse/canonicalSceneBrowseQuery';
import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import {
  isMovieLibrary,
  isVrLibrary,
  useMovieLibraryConfig,
  useVrLibraryIds,
} from './movieLibraries';
import MoviesPage from './movies/MoviesPage';
import VrScenesPage from './vr/VrScenesPage';

// Bloem: /scenes shows the Movies poster grid in a movie library, upstream's Scenes page with VR
// format chips and the library's name as heading (VrScenesPage) in a VR library, and upstream's Scenes page anywhere else. The
// library resolves as upstream's page does: ?library=, else the current library. Until the config
// (and, with movie or VR libraries, the library list) answers, no page shows, so a library never
// flashes the wrong page first. A failed config means upstream's page.

const BloemScenesRoute: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const libraries = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(libraries.data, requestedSceneBrowseLibrary(search));
  const { ids: movieLibraryIds, isPending: configPending } = useMovieLibraryConfig();
  const vrLibraryIds = useVrLibraryIds();
  const librariesMatter = movieLibraryIds.size > 0 || vrLibraryIds.size > 0;
  if (configPending || (librariesMatter && libraries.isPending)) {
    return (
      <div role="status" className="px-4 py-12 text-center text-sm text-pearl-500">
        {t`Loading…`}
      </div>
    );
  }
  if (isMovieLibrary(movieLibraryIds, libraryId)) return <MoviesPage />;
  // Keyed by library, so switching VR libraries starts again at All.
  if (isVrLibrary(vrLibraryIds, libraryId)) {
    const libraryName = libraries.data?.find(
      ({ id }) => id.toLowerCase() === libraryId?.toLowerCase()
    )?.name;
    return <VrScenesPage key={libraryId} libraryName={libraryName} />;
  }
  return <CanonicalScenes />;
};

export default BloemScenesRoute;
