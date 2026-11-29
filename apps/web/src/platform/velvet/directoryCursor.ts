import { useCallback, useEffect, useRef, useState } from 'react';

import { VelvetSdkError } from './sdkTransport';

/**
 * Core answers an entity-directory page `409 directory_cursor_expired` when the order its cursor
 * walks is gone: the snapshot of that catalog generation was evicted, the server
 * restarted, or (for a name search or attribute filter) the catalog changed. The cursor cannot
 * continue; the walk starts again.
 */
export const isDirectoryCursorExpired = (error: unknown): boolean =>
  error instanceof VelvetSdkError && error.code === 'directory_cursor_expired';

/** Restarts one walk may take before the expiry is shown as an error. */
export const DIRECTORY_RESTART_LIMIT = 2;

interface RestartableDirectoryQuery {
  error: unknown;
  /** Pages read so far; a page after the first succeeding means the walk is moving again. */
  data?: { pages: readonly unknown[] } | undefined;
}

export interface DirectoryCursorRestart {
  /** A restart is running: the list must not ask for more pages meanwhile. */
  restarting: boolean;
  /** The walk expired again after DIRECTORY_RESTART_LIMIT restarts: show the error. */
  exhausted: boolean;
  /** An operator's retry: allows the restarts again and runs one. */
  retry: () => void;
}

/**
 * Restarts a directory walk whose first page, next page or refetch answered expired. `restart`
 * must rebuild the walk's start, not resend the dead cursor: for an A-Z walk it refetches the
 * letter index (which rebuilds the snapshot and returns fresh letter cursors) and then resets the
 * infinite query, so it starts again from the new letter cursor or from no cursor. Restarts are
 * capped per walk (`scope`), and the count resets only when a page after the first succeeds, so an
 * order that expires as soon as it is rebuilt cannot loop: it ends in the error.
 */
export const useDirectoryCursorRestart = (
  query: RestartableDirectoryQuery,
  restart: () => Promise<unknown>,
  scope: string
): DirectoryCursorRestart => {
  const attempts = useRef({ scope, count: 0 });
  const [restarting, setRestarting] = useState(false);
  const [exhausted, setExhausted] = useState(false);
  const running = useRef(false);
  if (attempts.current.scope !== scope) {
    attempts.current = { scope, count: 0 };
  }
  const expired = isDirectoryCursorExpired(query.error);
  const pagesRead = query.data?.pages.length ?? 0;

  const run = useCallback(() => {
    if (running.current) return;
    running.current = true;
    attempts.current.count += 1;
    setRestarting(true);
    void restart()
      .catch(() => undefined)
      .finally(() => {
        running.current = false;
        setRestarting(false);
      });
  }, [restart]);

  useEffect(() => {
    setExhausted(false);
  }, [scope]);

  useEffect(() => {
    if (!expired || running.current) return;
    if (attempts.current.count >= DIRECTORY_RESTART_LIMIT) {
      setExhausted(true);
      return;
    }
    run();
  }, [expired, run]);

  useEffect(() => {
    if (!expired && pagesRead > 1) {
      attempts.current.count = 0;
      setExhausted(false);
    }
  }, [expired, pagesRead]);

  const retry = useCallback(() => {
    attempts.current.count = 0;
    setExhausted(false);
    run();
  }, [run]);

  return { restarting, exhausted, retry };
};

/**
 * Restarts a walk from a rebuilt start. `refetchStart` reads the walk's start again (for an A-Z
 * jump, the letter index, which rebuilds the snapshot and returns the letter's new cursor; else
 * no cursor). A new start is a new query key, which fetches from the start by itself; the same
 * start resets the walk's query so it is read again from its first page.
 */
export const restartDirectoryWalk = async (
  refetchStart: () => Promise<string>,
  currentStart: string,
  reset: () => Promise<unknown>
): Promise<void> => {
  const next = await refetchStart();
  if (next === currentStart) await reset();
};
