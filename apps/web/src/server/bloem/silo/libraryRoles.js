import { parseMovieLibraryIds } from '../config.js';

// Bloem: which Velvet libraries Silo's apps see as movie libraries and which as VR (the rest are scene libraries:
// a studio is a series, its scenes episodes), from the same settings as the web (BLOEM_MOVIE_LIBRARY_IDS,
// BLOEM_VR_LIBRARY_IDS).
export function siloLibraryRoles(env = process.env) {
  return {
    movieLibraryIds: parseMovieLibraryIds(env.BLOEM_MOVIE_LIBRARY_IDS),
    vrLibraryIds: parseMovieLibraryIds(env.BLOEM_VR_LIBRARY_IDS),
  };
}
