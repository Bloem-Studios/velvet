import { useQuery } from '@tanstack/react-query';
import { useSessionAuth } from '../app/context/SessionAuthProvider';
import { isUserDataUnavailableForPrincipal } from '../modules/user-data/userDataAvailability';
import { useAccountKey } from '../platform/query/accountQueries';
import { continueWatchingQueryOptions } from '../platform/query/continueWatchingQueryOptions';
import { playbackProgressQueryOptions } from '../platform/query/playbackProgressQueryOptions';
import type { PlaybackProgress } from './playbackProgressStore';

const EMPTY_PLAYBACK_PROGRESS: PlaybackProgress[] = [];

export function usePlaybackProgressItems(enabled: boolean): {
  items: PlaybackProgress[];
  isLoading: boolean;
} {
  const { user, isAuthenticated, isLoading: authLoading } = useSessionAuth();
  const account = useAccountKey();
  // TV mode (the in-app Jellyfin sign-in) included: Core for a signed-in browser, this browser's
  // own progress otherwise.
  const coreAvailable = isAuthenticated && user?.authDisabled !== true;
  const ready = enabled && !authLoading;
  const coreQuery = useQuery({
    ...continueWatchingQueryOptions({ source: 'core' }, account),
    enabled: ready && coreAvailable,
  });
  const useFallback = !coreAvailable || isUserDataUnavailableForPrincipal(coreQuery.error);
  const fallbackQuery = useQuery({
    ...playbackProgressQueryOptions({ source: 'core' }, account),
    enabled: ready && useFallback,
  });
  const query = useFallback ? fallbackQuery : coreQuery;
  return {
    items:
      ready && !query.isError ? (query.data ?? EMPTY_PLAYBACK_PROGRESS) : EMPTY_PLAYBACK_PROGRESS,
    isLoading: enabled && (authLoading || query.isLoading),
  };
}
