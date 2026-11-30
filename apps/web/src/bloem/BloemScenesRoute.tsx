import React from 'react';
import { useSearch } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';

import CanonicalScenes from '../app/pages/CanonicalScenes';
import { requestedSceneBrowseLibrary } from '../modules/browse/canonicalSceneBrowseQuery';
import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import { isMovieLibrary, useMovieLibraryIds } from './movieLibraries';
import MoviesPage from './movies/MoviesPage';

// Bloem: /scenes shows the Movies poster grid in a movie library and upstream's Scenes page
// anywhere else. The library resolves as upstream's page does: ?library=, else the current library.

const BloemScenesRoute: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const libraries = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(libraries.data, requestedSceneBrowseLibrary(search));
  const movieLibraryIds = useMovieLibraryIds();
  return isMovieLibrary(movieLibraryIds, libraryId) ? <MoviesPage /> : <CanonicalScenes />;
};

export default BloemScenesRoute;
