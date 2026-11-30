import { Router } from 'express';

// Bloem: gateway config the web client reads after sign-in. Today only the movie libraries,
// the library IDs in BLOEM_MOVIE_LIBRARY_IDS (comma-separated UUIDs). Read at request time, so
// the env is the single source and tests can pass their own.

const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Trim, keep valid UUIDs (lowercased), drop the rest and repeats. Unset or empty gives []. */
export function parseMovieLibraryIds(raw) {
  if (typeof raw !== 'string') return [];
  const ids = [];
  for (const part of raw.split(',')) {
    const id = part.trim().toLowerCase();
    if (UUID_PATTERN.test(id) && !ids.includes(id)) ids.push(id);
  }
  return ids;
}

export function createBloemConfigRouter({ requireAuth, env = process.env }) {
  const router = Router();
  router.get('/', requireAuth, (req, res) => {
    res.setHeader('Cache-Control', 'no-store');
    res.json({ movieLibraryIds: parseMovieLibraryIds(env.BLOEM_MOVIE_LIBRARY_IDS) });
  });
  return router;
}
