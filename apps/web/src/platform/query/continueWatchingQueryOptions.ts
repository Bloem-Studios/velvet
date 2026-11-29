import { queryOptions } from '@tanstack/react-query';

import type { PlaybackProgress } from '../../hooks/playbackProgressStore';
import { listAccountContinue, type ContinueList } from '../velvet/accountStateSdk';
import type { AccountToken } from '../../modules/user-data/accountState';
import { currentAccountKey, readAccountQuery } from './accountQueries';
import { queryKeys } from './keys';
import { isSessionAuthenticated } from './sessionAuthQueryOptions';

const CONTINUE_PAGE_SIZE = 50;
const CONTINUE_PAGE_CAP = 4;
export const HOME_CONTINUE_LIMIT = 20; // The banner plus 19 cards: 20 in-progress scenes on Home.

type ContinueItem = ContinueList['items'][number];

export type ContinueWatchingProgress = PlaybackProgress & { scene?: ContinueItem['scene'] };

const toCorePlaybackProgress = (item: ContinueItem): ContinueWatchingProgress => ({
  sceneId: item.scene.id,
  scene: item.scene,
  positionSeconds: item.positionMs / 1000,
  durationSeconds: item.durationMs / 1000,
  completed: false,
  updatedAt: Date.parse(item.updatedAt) / 1000,
});

// Signed-in users read Continue from Velvet Core; everyone else reads Browser-Stored Data.
const fetchCoreContinueWatching = async (
  signal: AbortSignal,
  account: AccountToken
): Promise<ContinueWatchingProgress[]> => {
  if (await isSessionAuthenticated()) {
    const items: ContinueWatchingProgress[] = [];
    let cursor: string | undefined;
    // Core can omit inaccessible scenes from a page while still advancing the cursor.
    for (let index = 0; index < CONTINUE_PAGE_CAP; index++) {
      const page = await listAccountContinue(
        signal,
        { limit: CONTINUE_PAGE_SIZE, cursor },
        account
      );
      items.push(...page.items.map(toCorePlaybackProgress));
      if (!page.nextCursor || page.nextCursor === cursor) break;
      cursor = page.nextCursor;
    }
    return items;
  }

  const { loadLocalPlaybackProgress } =
    await import('../../modules/user-data/localPlaybackProgress');
  return (
    await loadLocalPlaybackProgress(
      'Synchronized continue-watching state is temporarily unavailable.',
      account
    )
  )
    .filter((item) => !item.completed && item.positionSeconds > 0)
    .sort((left, right) => right.updatedAt - left.updatedAt);
};

export const continueWatchingQueryOptions = (
  input: { source: 'core' },
  account = currentAccountKey()
) =>
  queryOptions({
    queryKey: queryKeys.continueWatching(input.source, undefined, account),
    queryFn: ({ signal }) =>
      readAccountQuery(account, (token) => fetchCoreContinueWatching(signal, token)),
    staleTime: 30_000,
  });
