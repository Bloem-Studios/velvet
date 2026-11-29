import { submitLogout } from './logout';
import {
  beginOfflineLogout,
  finishOfflineAccountRetirement,
} from '../../modules/user-data/accountState';
import { queryClient } from '../query/client';
import { queryKeys } from '../query/keys';
import { accountSubject } from '../query/accountSubject';
import type { SessionUser } from '../query/sessionAuthQueryOptions';

const SESSION_EXPIRED_HEADER = 'X-Velvet-Session-Expired';

interface SessionExpiryFetchGuardOptions {
  logout?: () => void;
}

// Playback sessions are created by the player, and account changes are published by the account
// buckets, both of which load after startup; the guard is installed before them, so it loads them
// only when a session expires (and finds no playback session if no player has loaded yet).
const loadPlaybackSessions = () => import('../velvet/playbackSessions');
const loadAccountBuckets = () => import('../../modules/user-data/accountBuckets');

// An expired session is signed out like the sign-out button signs it out: the account the tab's
// session names is retired and stays retired until a signed-out answer or another verified
// account, even while that session is still cached. Only the first sign-out of the page, from
// either path, finishes the retirement and submits the sign-out.
export const expireSession = (): Promise<void> => {
  const cached = queryClient.getQueryData<SessionUser | null>(queryKeys.session());
  // Retired now, before anything awaits, as when the sign-out button is pressed.
  if (!beginOfflineLogout(accountSubject(cached))) return Promise.resolve();
  return loadPlaybackSessions()
    .then(({ clearPlaybackSessions }) => clearPlaybackSessions())
    .catch(() => console.warn('Playback sessions could not be cleared before sign-out.'))
    .then(() => loadAccountBuckets())
    .then(({ publishAccountChange }) => {
      // Other tabs of this browser retire the account too, as after the sign-out button.
      publishAccountChange();
    })
    .catch(() => console.warn('Other tabs could not be told of the sign-out.'))
    .then(() => finishOfflineAccountRetirement())
    .catch(() => console.warn('Private account cleanup will need to be retried.'))
    .finally(submitLogout);
};

export const installSessionExpiryFetchGuard = (
  options: SessionExpiryFetchGuardOptions = {}
): (() => void) => {
  const originalFetch = globalThis.fetch;
  const logout = options.logout ?? (() => void expireSession());
  let logoutStarted = false;

  const guardedFetch: typeof fetch = async (input, init) => {
    const response = await originalFetch(input, init);
    // The marker is authoritative on any status: the gateway can end a session on a route that
    // does not require authentication, which still answers 200.
    if (!logoutStarted && response.headers.get(SESSION_EXPIRED_HEADER) === 'true') {
      logoutStarted = true;
      logout();
    }
    return response;
  };

  globalThis.fetch = guardedFetch;
  return () => {
    if (globalThis.fetch === guardedFetch) globalThis.fetch = originalFetch;
  };
};
