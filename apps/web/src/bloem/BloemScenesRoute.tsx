import React from 'react';
import { useSearch } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import CanonicalScenes from '../app/pages/CanonicalScenes';
import { requestedSceneBrowseLibrary } from '../modules/browse/canonicalSceneBrowseQuery';
import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import { isMovieLibrary, useMovieLibraryConfig } from './movieLibraries';
import MoviesPage from './movies/MoviesPage';

// Bloem: /scenes shows the Movies poster grid in a movie library and upstream's Scenes page
// anywhere else. The library resolves as upstream's page does: ?library=, else the current library.
// Until the config (and, with movie libraries, the library list) answers, neither page shows, so
// a movie library never flashes upstream's Scenes first. A failed config means upstream's page.

const BloemScenesRoute: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const libraries = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(libraries.data, requestedSceneBrowseLibrary(search));
  const { ids: movieLibraryIds, isPending: configPending } = useMovieLibraryConfig();
  if (configPending || (movieLibraryIds.size > 0 && libraries.isPending)) {
    return (
      <div role="status" className="px-4 py-12 text-center text-sm text-pearl-500">
        {t`Loading…`}
      </div>
    );
  }
  return isMovieLibrary(movieLibraryIds, libraryId) ? <MoviesPage /> : <CanonicalScenes />;
};

export default BloemScenesRoute;
