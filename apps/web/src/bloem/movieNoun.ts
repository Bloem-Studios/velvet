import { useContext, useMemo } from 'react';
import { QueryClient, QueryClientContext, useQuery } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import { configService } from '../config/runtime';
import { sessionAuthQueryOptions } from '../platform/query/sessionAuthQueryOptions';
import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import { bloemConfigQueryOptions, isMovieLibrary } from './movieLibraries';

// Bloem: in a movie library the catalog's "scenes" are movies. Library browse surfaces ask
// useSceneNoun for the noun. Whole sentences ("No related scenes are available.") are not built
// from it: their call sites pick between two complete messages on `isMovies`, keeping upstream's
// message as is so its translations still apply.

export interface SceneNoun {
  /** True while the library being looked at is a movie library. */
  isMovies: boolean;
  /** "scene" or "movie". */
  one: string;
  /** "scenes" or "movies". */
  other: string;
  /** "Scene" or "Movie". */
  One: string;
  /** "Scenes" or "Movies". */
  Other: string;
}

// Upstream renders some of these surfaces in tests without a QueryClientProvider (as with
// ScenesNavLabel). There the queries run against this client, disabled, so the hook keeps the
// upstream wording instead of throwing; hooks are still called in the same order.
const NO_CLIENT = new QueryClient();

const NO_IDS: ReadonlySet<string> = new Set();

/**
 * The scene noun for a library: `preferred` names it (the entity's, the scene's or the route's
 * library) when the caller knows it; otherwise the current library applies.
 *
 * The hook only words things and never holds a surface up:
 * - It reads the gateway config (and, with no library named, the library list) only for a
 *   signed-in session, the one SessionAuthProvider already cached (switchCurrentLibrary checks it
 *   the same way). Signed out, both reads would be refused anyway; upstream's tests, which mock
 *   the session hook and leave that cache empty, see no new reads.
 * - A failed read is not retried when another surface mounts (retryOnMount: false). Retrying
 *   would put the config back to pending, and BloemSceneRoute shows "Loading…" while it is
 *   pending, unmounting the scene page that mounted this hook: a loop.
 * - Until the answers arrive, and whenever a read fails, it is the upstream noun.
 */
export const useSceneNoun = (...preferred: Array<string | undefined>): SceneNoun => {
  const client = useContext(QueryClientContext);
  const queryClient = client ?? NO_CLIENT;
  const session = useQuery({ ...sessionAuthQueryOptions(), enabled: false }, queryClient);
  const signedIn =
    Boolean(client) &&
    (configService.getConfigSync().VITE_DISABLE_AUTH === 'true' || Boolean(session.data));
  const named = preferred.some(Boolean);
  const libraries = useQuery(
    { ...librariesQueryOptions(), enabled: signedIn && !named, retryOnMount: false },
    queryClient
  );
  const config = useQuery(
    { ...bloemConfigQueryOptions(), enabled: signedIn, retryOnMount: false },
    queryClient
  );
  const movieIds = useMemo(
    () => (config.data ? new Set(config.data.movieLibraryIds) : NO_IDS),
    [config.data]
  );
  const libraryId = useResolvedLibraryId(libraries.data, ...preferred);
  return isMovieLibrary(movieIds, libraryId)
    ? { isMovies: true, one: t`movie`, other: t`movies`, One: t`Movie`, Other: t`Movies` }
    : { isMovies: false, one: t`scene`, other: t`scenes`, One: t`Scene`, Other: t`Scenes` };
};

/**
 * Favorites' empty-tab sentences for a movie library, in place of upstream's scene sentences
 * (Favorites.emptyTabText); undefined for the tabs that do not mention scenes.
 */
export const movieFavoritesEmptyText = (
  tab: string
): { title: string; hint: string } | undefined => {
  switch (tab) {
    case 'scenes':
      return {
        title: t`No movies saved yet`,
        hint: t`Save movies while browsing and they will appear here.`,
      };
    case 'history':
      return { title: t`No viewing history yet`, hint: t`Movies you watch will appear here.` };
    default:
      return undefined;
  }
};
