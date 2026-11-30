import React, { useContext } from 'react';
import { QueryClientContext, useQuery } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import { isMovieLibrary, useMovieLibraryIds } from './movieLibraries';

// Bloem: the nav entry for /scenes reads "Movies" while the current library is a movie library.

const MoviesOrScenes: React.FC = () => {
  const libraries = useQuery(librariesQueryOptions());
  const libraryId = useResolvedLibraryId(libraries.data);
  const movieLibraryIds = useMovieLibraryIds();
  return <>{isMovieLibrary(movieLibraryIds, libraryId) ? t`Movies` : t`Scenes`}</>;
};

// Upstream's shell tests render the nav without a QueryClientProvider; there it stays "Scenes".
const ScenesNavLabel: React.FC = () =>
  useContext(QueryClientContext) ? <MoviesOrScenes /> : <>{t`Scenes`}</>;

export default ScenesNavLabel;
