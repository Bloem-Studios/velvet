import React from 'react';
import { useParams } from '@tanstack/react-router';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import CanonicalSceneDetail from '../app/pages/CanonicalSceneDetail';
import {
  canonicalSceneQueryOptions,
  findCachedSceneListItem,
  isCanonicalSceneId,
} from '../platform/velvet/canonicalSceneQueries';
import { isMovieLibrary, useMovieLibraryConfig } from './movieLibraries';
import MoviePage from './movies/MoviePage';

// Bloem: /scene/$id shows the movie page when the scene is in a movie library and upstream's
// scene page anywhere else. Anything unknown (the config failed, the scene did not load, a
// legacy Stash id) falls back to upstream, which has its own loading and error states.

const BloemSceneRoute: React.FC = () => {
  const { id = '' } = useParams({ strict: false }) as { id?: string };
  const queryClient = useQueryClient();
  const { ids: movieLibraryIds, isPending: configPending } = useMovieLibraryConfig();
  const canonical = isCanonicalSceneId(id);
  const sceneQuery = useQuery({ ...canonicalSceneQueryOptions(id), enabled: canonical });
  // A list the viewer already loaded names the library before the scene itself arrives.
  const libraryId =
    sceneQuery.data?.library.id ??
    (canonical ? findCachedSceneListItem(queryClient, id)?.libraryId : undefined);

  if (!canonical || (!configPending && movieLibraryIds.size === 0)) return <CanonicalSceneDetail />;
  if (configPending || (libraryId === undefined && sceneQuery.isPending)) {
    // Neither layout yet: do not flash the wrong one.
    return (
      <div role="status" className="px-4 py-12 text-center text-sm text-pearl-500">
        {t`Loading…`}
      </div>
    );
  }
  return isMovieLibrary(movieLibraryIds, libraryId) ? (
    <MoviePage sceneId={id} />
  ) : (
    <CanonicalSceneDetail />
  );
};

export default BloemSceneRoute;
