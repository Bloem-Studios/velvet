import { queryOptions } from '@tanstack/react-query';

import { currentAccountKey, readAccountQuery } from './accountQueries';
import { queryKeys } from './keys';

// This browser's own playback progress, for sessions Core holds no user data for.
export const playbackProgressQueryOptions = (
  input: { source: 'core' },
  account = currentAccountKey()
) =>
  queryOptions({
    queryKey: queryKeys.playbackProgress(input.source, undefined, account),
    queryFn: () =>
      readAccountQuery(account, async (token) => {
        const { loadLocalPlaybackProgress } =
          await import('../../modules/user-data/localPlaybackProgress');
        return loadLocalPlaybackProgress(
          'Synchronized playback progress is temporarily unavailable.',
          token
        );
      }),
    staleTime: 30_000,
  });
